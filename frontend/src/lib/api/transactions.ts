import { getAppConfig } from '$lib/config';
import { buildAuthHeaders } from './headers';
import type {
	AccountItem,
	BulkTransactionPayload,
	BulkTransactionResult,
	CreateAccountPayload,
	CreateTransactionPayload,
	PendingAlertItem,
	ReplaceSplitsPayload,
	SolvencyReport,
	TransactionItemModel,
	UpdateAccountPayload,
	UpdateTransactionPayload
} from '$lib/types/transaction';

function num(val: unknown): number {
	if (typeof val === 'number') return val;
	if (typeof val === 'string') {
		const parsed = Number(val);
		return Number.isFinite(parsed) ? parsed : 0;
	}
	return 0;
}

async function authHeaders(): Promise<HeadersInit> {
	return buildAuthHeaders();
}

function mapTransaction(raw: any): TransactionItemModel {
	return {
		id: raw.id,
		accountId: raw.account_id,
		origin: raw.origin ?? 'BANK_FEED',
		status: raw.status ?? 'POSTED',
		amount: num(raw.amount),
		merchantRaw: raw.merchant_raw,
		merchantClean: raw.merchant_clean ?? null,
		categoryId: raw.category_id ?? null,
		plannedIncomeId: raw.planned_income_id ?? null,
		transactionDate: String(raw.transaction_date).slice(0, 10),
		budgetMonth: raw.budget_month ? String(raw.budget_month).slice(0, 7) : null,
		userNotes: raw.user_notes ?? null,
		isCleared: Boolean(raw.is_cleared),
		isTransfer: Boolean(raw.is_transfer),
		transferLinkedTransactionId: raw.transfer_linked_transaction_id ?? null,
		isSyntheticTransfer: Boolean(raw.is_synthetic_transfer),
		categorizedBy: raw.categorized_by === 'RULE' ? 'RULE' : 'MANUAL',
		appliedRuleId: raw.applied_rule_id ?? null,
		needsReview: Boolean(raw.needs_review),
		reviewIgnored: Boolean(raw.review_ignored),
		pendingDropped: Boolean(raw.pending_dropped),
		pendingMissingSince: raw.pending_missing_since ?? null,
		settledDelta: raw.settled_delta != null ? num(raw.settled_delta) : null,
		linkedReceiptIds: Array.isArray(raw.linked_receipt_ids) ? raw.linked_receipt_ids : undefined,
		splits: Array.isArray(raw.splits)
			? raw.splits.map((s: any) => ({
					id: s.id,
					amount: num(s.amount),
					categoryId: s.category_id ?? null,
					plannedIncomeId: s.planned_income_id ?? null,
					userNotes: s.user_notes ?? null
				}))
			: undefined
	};
}

export async function fetchTransactions(params?: {
	accountId?: string;
	categoryId?: string;
	status?: string;
	month?: string;
	toReview?: boolean;
	page?: number;
	limit?: number;
}): Promise<{ items: TransactionItemModel[]; total: number }> {
	const { apiBaseUrl } = getAppConfig();
	const qs = new URLSearchParams();
	if (params?.accountId) qs.set('account_id', params.accountId);
	if (params?.categoryId) qs.set('category_id', params.categoryId);
	if (params?.status) qs.set('status', params.status);
	if (params?.month) qs.set('month', params.month);
	if (params?.toReview) qs.set('to_review', 'true');
	if (params?.page) qs.set('page', String(params.page));
	if (params?.limit) qs.set('limit', String(params.limit));

	const query = qs.toString();
	const res = await fetch(`${apiBaseUrl}/api/v1/transactions${query ? `?${query}` : ''}`, {
		headers: await authHeaders()
	});
	if (!res.ok) {
		throw new Error(`Failed to fetch transactions (${res.status})`);
	}
	const data = await res.json();
	return {
		items: Array.isArray(data.items) ? data.items.map(mapTransaction) : [],
		total: Number(data.total ?? 0)
	};
}

export async function fetchAllTransactions(params?: {
	accountId?: string;
	categoryId?: string;
	status?: string;
	month?: string;
	toReview?: boolean;
	limit?: number;
}): Promise<{ items: TransactionItemModel[]; total: number }> {
	const pageLimit = Math.min(200, Math.max(1, params?.limit ?? 200));
	const first = await fetchTransactions({ ...params, page: 1, limit: pageLimit });
	const items = [...first.items];
	const seen = new Set(items.map((t) => t.id));
	const total = Math.max(first.total, items.length);

	let page = 2;
	const maxPages = 50;
	while (items.length < total && first.items.length > 0 && page <= maxPages) {
		const next = await fetchTransactions({ ...params, page, limit: pageLimit });
		if (next.items.length === 0) break;
		let added = 0;
		for (const tx of next.items) {
			if (!seen.has(tx.id)) {
				seen.add(tx.id);
				items.push(tx);
				added++;
			}
		}
		if (added === 0) break;
		page++;
	}

	return { items, total };
}

export async function createTransaction(payload: CreateTransactionPayload): Promise<TransactionItemModel> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(`${apiBaseUrl}/api/v1/transactions`, {
		method: 'POST',
		headers: await authHeaders(),
		body: JSON.stringify({
			account_id: payload.accountId,
			total_amount: payload.totalAmount,
			merchant_raw: payload.merchantRaw,
			category_id: payload.categoryId ?? null,
			transaction_date: `${payload.transactionDate}T00:00:00Z`,
			user_notes: payload.userNotes ?? '',
			splits: payload.splits?.map((s) => ({
				amount: s.amount,
				category_id: s.categoryId,
				user_notes: s.userNotes ?? ''
			}))
		})
	});
	if (!res.ok) {
		const errBody = await res.json().catch(() => ({}));
		throw new Error(errBody.error || `Failed to create transaction (${res.status})`);
	}
	return mapTransaction(await res.json());
}

export async function updateTransaction(
	id: string,
	payload: UpdateTransactionPayload
): Promise<TransactionItemModel> {
	const { apiBaseUrl } = getAppConfig();
	const body: Record<string, unknown> = {};
	if (payload.clearCategory) {
		body.clear_category = true;
	} else if (payload.categoryId !== undefined) {
		body.category_id = payload.categoryId;
	}
	if (payload.clearPlannedIncome) {
		body.clear_planned_income = true;
	} else if (payload.plannedIncomeId !== undefined) {
		body.planned_income_id = payload.plannedIncomeId;
	}
	if (payload.merchantClean !== undefined) body.merchant_clean = payload.merchantClean;
	if (payload.userNotes !== undefined) body.user_notes = payload.userNotes;
	if (payload.status !== undefined) body.status = payload.status;
	if (payload.isCleared !== undefined) body.is_cleared = payload.isCleared;
	if (payload.amount !== undefined) body.amount = payload.amount;
	if (payload.approveReview !== undefined) body.approve_review = payload.approveReview;
	if (payload.clearBudgetMonth) {
		body.clear_budget_month = true;
	} else if (payload.budgetMonth !== undefined) {
		body.budget_month = payload.budgetMonth;
	}
	if (payload.reviewIgnored !== undefined) body.review_ignored = payload.reviewIgnored;

	const res = await fetch(`${apiBaseUrl}/api/v1/transactions/${encodeURIComponent(id)}`, {
		method: 'PATCH',
		headers: await authHeaders(),
		body: JSON.stringify(body)
	});
	if (!res.ok) {
		const errBody = await res.json().catch(() => ({}));
		throw new Error(errBody.error || `Failed to update transaction (${res.status})`);
	}
	return mapTransaction(await res.json());
}

export async function replaceTransactionSplits(
	id: string,
	payload: ReplaceSplitsPayload
): Promise<TransactionItemModel> {
	const { apiBaseUrl } = getAppConfig();
	const body: Record<string, unknown> = {
		splits: payload.splits.map((s) => ({
			amount: s.amount,
			category_id: s.categoryId ?? null,
			planned_income_id: s.plannedIncomeId ?? null,
			user_notes: s.userNotes ?? ''
		}))
	};
	if (payload.categoryId !== undefined) body.category_id = payload.categoryId;
	if (payload.plannedIncomeId !== undefined) body.planned_income_id = payload.plannedIncomeId;

	const res = await fetch(`${apiBaseUrl}/api/v1/transactions/${encodeURIComponent(id)}/splits`, {
		method: 'PUT',
		headers: await authHeaders(),
		body: JSON.stringify(body)
	});
	if (!res.ok) {
		const errBody = await res.json().catch(() => ({}));
		throw new Error(errBody.error || `Failed to update transaction splits (${res.status})`);
	}
	return mapTransaction(await res.json());
}

export async function ignoreReviewBefore(beforeMonth: string): Promise<{ updated: number }> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(`${apiBaseUrl}/api/v1/transactions/ignore-review-before`, {
		method: 'POST',
		headers: await authHeaders(),
		body: JSON.stringify({ before_month: beforeMonth })
	});
	if (!res.ok) {
		const errBody = await res.json().catch(() => ({}));
		throw new Error(errBody.error || `Failed to skip older reviews (${res.status})`);
	}
	return res.json();
}

export async function deleteTransaction(id: string): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(`${apiBaseUrl}/api/v1/transactions/${encodeURIComponent(id)}`, {
		method: 'DELETE',
		headers: await authHeaders()
	});
	if (!res.ok) {
		const errBody = await res.json().catch(() => ({}));
		throw new Error(errBody.error || `Failed to delete transaction (${res.status})`);
	}
}

export async function bulkUpdateTransactions(
	payload: BulkTransactionPayload
): Promise<BulkTransactionResult> {
	const { apiBaseUrl } = getAppConfig();
	const body: Record<string, unknown> = {
		transaction_ids: payload.transactionIds,
		action: payload.action
	};
	if (payload.clearCategory) {
		body.clear_category = true;
	} else if (payload.categoryId !== undefined) {
		body.category_id = payload.categoryId;
	}
	if (payload.userNotes !== undefined) {
		body.user_notes = payload.userNotes;
	}

	const res = await fetch(`${apiBaseUrl}/api/v1/transactions/bulk`, {
		method: 'POST',
		headers: await authHeaders(),
		body: JSON.stringify(body)
	});
	if (!res.ok) {
		const errBody = await res.json().catch(() => ({}));
		throw new Error(errBody.error || `Failed to run bulk action (${res.status})`);
	}
	const data = await res.json();
	return {
		processed: Number(data.processed ?? 0),
		skipped: Number(data.skipped ?? 0)
	};
}

export async function fetchMergeCandidates(pendingId: string): Promise<TransactionItemModel[]> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(
		`${apiBaseUrl}/api/v1/transactions/${encodeURIComponent(pendingId)}/merge-candidates`,
		{
			headers: await authHeaders()
		}
	);
	if (!res.ok) {
		const errBody = await res.json().catch(() => ({}));
		throw new Error(errBody.error || `Failed to load merge candidates (${res.status})`);
	}
	const data = await res.json();
	return Array.isArray(data.candidates) ? data.candidates.map(mapTransaction) : [];
}

export async function mergePendingTransaction(
	pendingId: string,
	targetTransactionId: string
): Promise<TransactionItemModel> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(
		`${apiBaseUrl}/api/v1/transactions/${encodeURIComponent(pendingId)}/merge`,
		{
			method: 'POST',
			headers: await authHeaders(),
			body: JSON.stringify({ target_transaction_id: targetTransactionId })
		}
	);
	if (!res.ok) {
		const errBody = await res.json().catch(() => ({}));
		throw new Error(errBody.error || `Failed to merge pending transaction (${res.status})`);
	}
	return mapTransaction(await res.json());
}

function mapAccount(a: any): AccountItem {
	return {
		id: a.id,
		name: a.name,
		type: a.type,
		currentBalance: num(a.current_balance),
		isOnBudget: Boolean(a.is_on_budget),
		cardMode: a.card_mode ?? 'PAY_IN_FULL',
		aprPercentage: num(a.apr_percentage),
		externalAccountId: a.external_account_id ?? null,
		simplefinLinkedCount: typeof a.simplefin_linked_count === 'number' ? a.simplefin_linked_count : 0,
		simplefinExternalIds: Array.isArray(a.simplefin_external_ids) ? a.simplefin_external_ids : [],
		simplefinOrgKey: a.simplefin_org_key ?? null,
		simplefinBalanceOnly: Boolean(a.simplefin_balance_only),
		syncProvider:
			a.sync_provider ??
			(a.plaid_account_id
				? 'plaid'
				: a.stripe_account_id
					? 'stripe'
					: a.external_account_id || a.simplefin_linked_count > 0 || a.simplefin_org_key
						? 'simplefin'
						: 'manual'),
		plaidAccountId: a.plaid_account_id ?? null,
		plaidInstitutionName: a.plaid_institution_name ?? null,
		plaidItemStatus: a.plaid_item_status ?? null,
		stripeAccountId: a.stripe_account_id ?? null,
		stripeInstitutionName: a.stripe_institution_name ?? null,
		stripeAccountStatus: a.stripe_account_status ?? null,
		initialDebtBaseline: num(a.initial_debt_baseline),
		statementDueDay: a.statement_due_day ?? null,
		debtPayoffCategoryId: a.debt_payoff_category_id ?? null
	};
}

export async function fetchAccounts(): Promise<AccountItem[]> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(`${apiBaseUrl}/api/v1/accounts`, {
		headers: await authHeaders()
	});
	if (!res.ok) {
		throw new Error(`Failed to fetch accounts (${res.status})`);
	}
	const raw = await res.json();
	if (!Array.isArray(raw)) return [];
	return raw.map(mapAccount);
}

export async function createAccount(payload: CreateAccountPayload): Promise<AccountItem> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(`${apiBaseUrl}/api/v1/accounts`, {
		method: 'POST',
		headers: await authHeaders(),
		body: JSON.stringify({
			name: payload.name,
			type: payload.type,
			current_balance: payload.currentBalance,
			is_on_budget: payload.isOnBudget,
			card_mode: payload.cardMode ?? 'PAY_IN_FULL',
			initial_debt_baseline: payload.initialDebtBaseline ?? 0,
			apr_percentage: payload.aprPercentage ?? 0,
			statement_due_day: payload.statementDueDay ?? null,
			debt_payoff_category_id: payload.debtPayoffCategoryId ?? null
		})
	});
	if (!res.ok) {
		const errBody = await res.json().catch(() => ({}));
		throw new Error(errBody.error || `Failed to create account (${res.status})`);
	}
	return mapAccount(await res.json());
}

export async function updateAccount(id: string, payload: UpdateAccountPayload): Promise<AccountItem> {
	const { apiBaseUrl } = getAppConfig();
	const body: Record<string, unknown> = {};
	if (payload.name !== undefined) body.name = payload.name;
	if (payload.type !== undefined) body.type = payload.type;
	if (payload.currentBalance !== undefined) body.current_balance = payload.currentBalance;
	if (payload.isOnBudget !== undefined) body.is_on_budget = payload.isOnBudget;
	if (payload.cardMode !== undefined) body.card_mode = payload.cardMode;
	if (payload.initialDebtBaseline !== undefined) body.initial_debt_baseline = payload.initialDebtBaseline;
	if (payload.aprPercentage !== undefined) body.apr_percentage = payload.aprPercentage;
	if (payload.statementDueDay !== undefined) body.statement_due_day = payload.statementDueDay;
	if (payload.clearStatementDueDay !== undefined) body.clear_statement_due_day = payload.clearStatementDueDay;
	if (payload.debtPayoffCategoryId !== undefined) body.debt_payoff_category_id = payload.debtPayoffCategoryId;
	if (payload.clearDebtPayoffCategory !== undefined) body.clear_debt_payoff_category = payload.clearDebtPayoffCategory;
	if (payload.unlinkExternal !== undefined) body.unlink_external = payload.unlinkExternal;
	if (payload.simplefinBalanceOnly !== undefined) body.simplefin_balance_only = payload.simplefinBalanceOnly;
	if (payload.simplefinOrgKey !== undefined) body.simplefin_org_key = payload.simplefinOrgKey;
	if (payload.clearSimplefinOrgKey !== undefined) body.clear_simplefin_org_key = payload.clearSimplefinOrgKey;
	if (payload.recordBalanceAdjustment !== undefined) body.record_balance_adjustment = payload.recordBalanceAdjustment;

	const res = await fetch(`${apiBaseUrl}/api/v1/accounts/${encodeURIComponent(id)}`, {
		method: 'PATCH',
		headers: await authHeaders(),
		body: JSON.stringify(body)
	});
	if (!res.ok) {
		const errBody = await res.json().catch(() => ({}));
		throw new Error(errBody.error || `Failed to update account (${res.status})`);
	}
	return mapAccount(await res.json());
}

export async function deleteAccount(id: string): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(`${apiBaseUrl}/api/v1/accounts/${encodeURIComponent(id)}`, {
		method: 'DELETE',
		headers: await authHeaders()
	});
	if (!res.ok) {
		const errBody = await res.json().catch(() => ({}));
		throw new Error(errBody.error || `Failed to delete account (${res.status})`);
	}
}

export async function fetchSolvencyReport(): Promise<SolvencyReport> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(`${apiBaseUrl}/api/v1/accounts/solvency`, {
		headers: await authHeaders()
	});
	if (!res.ok) {
		throw new Error(`Failed to fetch solvency report (${res.status})`);
	}
	const raw = await res.json();
	return {
		totalLiquidCash: num(raw.total_liquid_cash),
		totalCreditCardDebt: num(raw.total_credit_card_debt),
		solvencyBuffer: num(raw.solvency_buffer),
		isFloatingDebt: Boolean(raw.is_floating_debt),
		floatingDebtAmount: num(raw.floating_debt_amount),
		totalReservedInFunds: num(raw.total_reserved_in_funds),
		unreservedCash: raw.unreserved_cash != null ? num(raw.unreserved_cash) : num(raw.solvency_buffer),
		accountReservations: Array.isArray(raw.account_reservations)
			? raw.account_reservations.map((ar: any) => ({
					accountId: ar.account_id,
					reservedTotal: num(ar.reserved_total),
					funds: Array.isArray(ar.funds)
						? ar.funds.map((f: any) => ({
								categoryId: f.category_id,
								name: f.name,
								balance: num(f.balance)
							}))
						: []
				}))
			: []
	};
}

export async function fetchTransferCandidates(txId: string): Promise<TransactionItemModel[]> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(
		`${apiBaseUrl}/api/v1/transactions/${encodeURIComponent(txId)}/transfer-candidates`,
		{
			headers: await authHeaders()
		}
	);
	if (!res.ok) {
		const errBody = await res.json().catch(() => ({}));
		throw new Error(errBody.error || `Failed to load transfer candidates (${res.status})`);
	}
	const data = await res.json();
	return Array.isArray(data.items) ? data.items.map(mapTransaction) : [];
}

export async function linkTransactionAsTransfer(
	txId: string,
	payload: { counterpartTransactionId?: string; targetAccountId?: string }
): Promise<TransactionItemModel> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(
		`${apiBaseUrl}/api/v1/transactions/${encodeURIComponent(txId)}/link-transfer`,
		{
			method: 'POST',
			headers: await authHeaders(),
			body: JSON.stringify({
				counterpart_transaction_id: payload.counterpartTransactionId ?? undefined,
				target_account_id: payload.targetAccountId ?? undefined
			})
		}
	);
	if (!res.ok) {
		const errBody = await res.json().catch(() => ({}));
		throw new Error(errBody.error || `Failed to link transfer (${res.status})`);
	}
	return mapTransaction(await res.json());
}

export async function unlinkTransactionTransfer(txId: string): Promise<TransactionItemModel> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(
		`${apiBaseUrl}/api/v1/transactions/${encodeURIComponent(txId)}/link-transfer`,
		{
			method: 'DELETE',
			headers: await authHeaders()
		}
	);
	if (!res.ok) {
		const errBody = await res.json().catch(() => ({}));
		throw new Error(errBody.error || `Failed to unlink transfer (${res.status})`);
	}
	return mapTransaction(await res.json());
}

function mapPendingAlert(raw: any): PendingAlertItem {
	return {
		id: raw.id,
		accountId: raw.account_id ?? null,
		accountName: raw.account_name ?? null,
		transactionId: raw.transaction_id ?? null,
		provider: raw.provider === 'PLAID' ? 'PLAID' : 'SIMPLEFIN',
		kind: raw.kind === 'PRUNED' ? 'PRUNED' : 'DROPPED',
		merchantName: raw.merchant_name ?? '',
		amount: num(raw.amount),
		transactionDate: String(raw.transaction_date ?? '').slice(0, 10),
		createdAt: raw.created_at ?? '',
		notifiedAt: raw.notified_at ?? null
	};
}

// fetchPendingAlerts returns the workspace's undismissed pending_unmerged_alerts rows, newest
// first. These back the actionable Budget-page banner for dropped / automatically removed
// pending transactions.
export async function fetchPendingAlerts(): Promise<PendingAlertItem[]> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(`${apiBaseUrl}/api/v1/transactions/pending-alerts`, {
		headers: await authHeaders()
	});
	if (!res.ok) {
		throw new Error(`Failed to fetch pending alerts (${res.status})`);
	}
	const data = await res.json();
	return Array.isArray(data.alerts) ? data.alerts.map(mapPendingAlert) : [];
}

// dismissPendingAlerts closes a single alert by id, or every active alert when dismissAll is
// set, and returns how many rows were dismissed.
export async function dismissPendingAlerts(options: {
	id?: string;
	dismissAll?: boolean;
}): Promise<number> {
	const { apiBaseUrl } = getAppConfig();
	const body: Record<string, unknown> = {};
	if (options.dismissAll) {
		body.dismiss_all = true;
	} else if (options.id) {
		body.id = options.id;
	}
	const res = await fetch(`${apiBaseUrl}/api/v1/transactions/pending-alerts/dismiss`, {
		method: 'POST',
		headers: await authHeaders(),
		body: JSON.stringify(body)
	});
	if (!res.ok) {
		const errBody = await res.json().catch(() => ({}));
		throw new Error(errBody.error || `Failed to dismiss pending alerts (${res.status})`);
	}
	const data = await res.json();
	return Number(data.dismissed ?? 0);
}

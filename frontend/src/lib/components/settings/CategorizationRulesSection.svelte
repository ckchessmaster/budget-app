<script lang="ts">
	import { onMount } from 'svelte';
	import {
		applyCategorizationRule,
		deleteCategorizationRule,
		fetchCategorizationRules,
		reorderCategorizationRules,
		updateCategorizationRule
	} from '$lib/api/categorization';
	import { fetchPrivacyStatus } from '$lib/api/privacy';
	import type { CategoryBudget, PlannedIncome } from '$lib/types/budget';
	import type { CategorizationRule } from '$lib/types/categorization';
	import type { AccountItem } from '$lib/types/transaction';
	import RuleModal from './RuleModal.svelte';

	interface Props {
		categories: CategoryBudget[];
		incomes?: PlannedIncome[];
		accounts: AccountItem[];
		initialRules?: CategorizationRule[];
		readOnly?: boolean;
	}

	let { categories, incomes = [], accounts, initialRules, readOnly = false }: Props = $props();

	let rules = $state<CategorizationRule[]>([]);
	let loading = $state(false);
	let errorMsg = $state<string | null>(null);
	let feedbackMsg = $state<string | null>(null);
	let busyId = $state<string | null>(null);
	let isModalOpen = $state(false);
	let editingRule = $state<CategorizationRule | null>(null);
	let privacyConnected = $state(false);

	let categoryById = $derived(new Map(categories.map((c) => [c.id, c])));
	let accountById = $derived(new Map(accounts.map((a) => [a.id, a])));
	let orphanedRules = $derived(rules.filter((r) => Boolean(r.isOrphaned)));

	$effect(() => {
		if (initialRules) {
			rules = initialRules;
		}
	});

	export async function refreshRules() {
		loading = true;
		errorMsg = null;
		try {
			rules = await fetchCategorizationRules();
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to load categorization rules.';
		} finally {
			loading = false;
		}
	}

	onMount(() => {
		if (!initialRules) {
			void refreshRules();
		}
		void fetchPrivacyStatus()
			.then((st) => {
				privacyConnected = Boolean(st.connected && st.is_enabled);
			})
			.catch(() => {
				privacyConnected = false;
			});
	});

	async function handleToggleActive(rule: CategorizationRule) {
		busyId = rule.id;
		errorMsg = null;
		feedbackMsg = null;
		try {
			const updated = await updateCategorizationRule(rule.id, {
				matchType: rule.matchType,
				merchantPattern: rule.merchantPattern,
				accountId: rule.accountId,
				direction: rule.direction,
				minAmount: rule.minAmount,
				maxAmount: rule.maxAmount,
				categoryId: rule.categoryId,
				plannedIncomeName: rule.plannedIncomeName,
				markAsTransfer: Boolean(rule.markAsTransfer),
				renameMerchant: rule.renameMerchant,
				requireReview: rule.requireReview,
				isActive: !rule.isActive
			});
			rules = rules.map((r) => (r.id === rule.id ? updated : r));
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to update rule.';
		} finally {
			busyId = null;
		}
	}

	async function handleMove(index: number, delta: -1 | 1) {
		const target = index + delta;
		if (target < 0 || target >= rules.length) return;
		const reordered = [...rules];
		const [item] = reordered.splice(index, 1);
		reordered.splice(target, 0, item);
		rules = reordered;

		busyId = item.id;
		errorMsg = null;
		try {
			rules = await reorderCategorizationRules(reordered.map((r) => r.id));
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to reorder rules.';
			await refreshRules();
		} finally {
			busyId = null;
		}
	}

	async function handleApplyNow(rule: CategorizationRule) {
		busyId = rule.id;
		errorMsg = null;
		feedbackMsg = null;
		try {
			const count = await applyCategorizationRule(rule.id);
			feedbackMsg =
				count > 0
					? `Rule "${rule.merchantPattern}" applied to ${count} uncategorized transaction${count === 1 ? '' : 's'}.`
					: `No uncategorized transactions matched "${rule.merchantPattern}".`;
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to apply rule.';
		} finally {
			busyId = null;
		}
	}

	async function handleDelete(rule: CategorizationRule) {
		busyId = rule.id;
		errorMsg = null;
		feedbackMsg = null;
		try {
			await deleteCategorizationRule(rule.id);
			rules = rules.filter((r) => r.id !== rule.id);
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to delete rule.';
		} finally {
			busyId = null;
		}
	}

	function formatTarget(rule: CategorizationRule): string {
		if (rule.markAsTransfer) return 'Transfer / Excluded';
		if (rule.plannedIncomeName) return `Income: ${rule.plannedIncomeName}`;
		if (rule.categoryId) {
			return (
				categoryById.get(rule.categoryId)?.name ??
				rule.targetCategoryName ??
				'Missing Category'
			);
		}
		return rule.targetCategoryName ? `${rule.targetCategoryName} (Deleted)` : 'Deleted Category';
	}

	const MATCH_TYPE_LABELS: Record<string, string> = {
		CONTAINS: 'Contains',
		STARTS_WITH: 'Starts with',
		ENDS_WITH: 'Ends with',
		EXACT: 'Exact',
		REGEX: 'Regex'
	};

	function formatConditions(rule: CategorizationRule): string[] {
		const tags: string[] = [];
		tags.push(MATCH_TYPE_LABELS[rule.matchType] ?? 'Contains');
		if (rule.direction !== 'ANY') {
			tags.push(rule.direction === 'EXPENSE' ? 'Expense' : 'Inflow');
		}
		if (rule.accountId) {
			tags.push(accountById.get(rule.accountId)?.name ?? 'Specific account');
		}
		if (rule.minAmount != null || rule.maxAmount != null) {
			const minStr = rule.minAmount != null ? `$${rule.minAmount}` : '$0';
			const maxStr = rule.maxAmount != null ? `$${rule.maxAmount}` : '∞';
			tags.push(`${minStr}–${maxStr}`);
		}
		if (rule.requireReview) {
			tags.push('Requires review');
		}
		return tags;
	}
</script>

<div class="space-y-4" data-testid="categorization-rules-section">
	<div class="flex flex-wrap items-start justify-between gap-3">
		<div>
			<h3 class="text-base font-bold text-ink-primary">Categorization Rules</h3>
			<p class="text-xs text-ink-secondary">
				Priority-ordered rules run automatically on uncategorized transactions during bank sync.
			</p>
		</div>

		{#if !readOnly}
			<button
				type="button"
				data-testid="new-rule-btn"
				data-tip-anchor="rules-create"
				onclick={() => {
					editingRule = null;
					isModalOpen = true;
				}}
				class="px-3 py-1.5 rounded-lg text-xs font-semibold bg-emerald-600 hover:bg-emerald-500 text-white"
			>
				+ New Rule
			</button>
		{/if}
	</div>

	{#if orphanedRules.length > 0}
		<div
			role="alert"
			data-testid="orphaned-rules-warning"
			class="rounded-lg border border-amber-300 dark:border-amber-500/40 bg-amber-50 dark:bg-amber-500/10 px-3 py-2.5 text-xs text-amber-900 dark:text-amber-200 space-y-1"
		>
			<p class="font-semibold">
				{orphanedRules.length} orphaned categorization {orphanedRules.length === 1 ? 'rule needs' : 'rules need'} attention
			</p>
			<p class="text-[11px] opacity-90">
				Their target category or planned income is missing from the current month's budget. Orphaned rules are skipped during sync until reassigned or deleted.
			</p>
		</div>
	{/if}

	{#if errorMsg}
		<div role="alert" class="rounded-lg border border-rose-200 dark:border-rose-500/30 bg-rose-50 dark:bg-rose-500/10 px-3 py-2 text-xs text-rose-700 dark:text-rose-300">
			{errorMsg}
		</div>
	{/if}

	{#if feedbackMsg}
		<div class="rounded-lg border border-emerald-200 dark:border-emerald-500/30 bg-emerald-50 dark:bg-emerald-500/10 px-3 py-2 text-xs text-emerald-800 dark:text-emerald-200">
			{feedbackMsg}
		</div>
	{/if}

	{#if loading && rules.length === 0}
		<p class="text-xs text-ink-secondary">Loading rules...</p>
	{:else if rules.length === 0}
		<div class="rounded-xl border border-dashed border-border p-5 text-center space-y-1">
			<p class="text-xs font-medium text-ink-primary">No categorization rules yet</p>
			<p class="text-[11px] text-ink-secondary">
				Create a rule here or click "Always apply rule" right after categorizing a transaction.
			</p>
		</div>
	{:else}
		<div data-tip-anchor="rules-list" class="divide-y divide-border rounded-xl border border-border overflow-hidden">
			{#each rules as rule, idx (rule.id)}
				<div
					data-testid="rule-row"
					class="p-3.5 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between bg-surface {!rule.isActive
						? 'opacity-60'
						: ''}"
				>
					<div class="w-full sm:w-auto sm:min-w-0 sm:flex-1 space-y-1.5">
						<div class="flex items-center gap-2 flex-wrap min-w-0">
							<span class="text-[10px] font-mono text-ink-muted shrink-0">#{idx + 1}</span>
							<span class="text-xs font-semibold text-ink-primary break-words min-w-0">
								"{rule.merchantPattern}"
							</span>
							<span class="text-xs text-ink-muted shrink-0">&rarr;</span>
							<span
								class="inline-flex items-center rounded-full px-2 py-0.5 text-[11px] font-semibold max-w-full break-words {rule.isOrphaned
									? 'bg-amber-100 dark:bg-amber-500/20 text-amber-800 dark:text-amber-300'
									: rule.markAsTransfer
										? 'bg-slate-100 dark:bg-slate-500/20 text-slate-700 dark:text-slate-300'
										: 'bg-emerald-50 dark:bg-emerald-500/15 text-emerald-700 dark:text-emerald-300'}"
							>
								{formatTarget(rule)}
							</span>
							{#if rule.isOrphaned}
								<span
									data-testid="rule-orphaned-badge"
									title={rule.orphanReason || 'Target is missing from the current month'}
									class="inline-flex items-center rounded-full bg-rose-100 dark:bg-rose-500/20 text-rose-700 dark:text-rose-300 px-2 py-0.5 text-[10px] font-bold"
								>
									Orphaned
								</span>
							{/if}
							{#if rule.renameMerchant}
								<span class="text-[11px] text-ink-secondary break-words min-w-0">
									(Rename: {rule.renameMerchant})
								</span>
							{/if}
						</div>

						<div class="flex flex-wrap items-center gap-1.5">
							{#each formatConditions(rule) as tag (tag)}
								<span class="text-[10px] px-1.5 py-0.5 rounded bg-subtle text-ink-secondary">
									{tag}
								</span>
							{/each}
						</div>
					</div>

					{#if !readOnly}
						<div class="flex flex-wrap items-center gap-1.5 w-full sm:w-auto sm:shrink-0">
							<button
								type="button"
								aria-label={`Move rule ${idx + 1} up`}
								disabled={idx === 0 || busyId === rule.id}
								onclick={() => void handleMove(idx, -1)}
								class="px-2 py-1 rounded border border-border bg-surface text-[11px] text-ink-secondary hover:bg-surface-hover hover:text-ink-primary disabled:opacity-40 transition-colors"
							>
								↑
							</button>
							<button
								type="button"
								aria-label={`Move rule ${idx + 1} down`}
								disabled={idx === rules.length - 1 || busyId === rule.id}
								onclick={() => void handleMove(idx, 1)}
								class="px-2 py-1 rounded border border-border bg-surface text-[11px] text-ink-secondary hover:bg-surface-hover hover:text-ink-primary disabled:opacity-40 transition-colors"
							>
								↓
							</button>
							<button
								type="button"
								disabled={busyId === rule.id}
								onclick={() => void handleToggleActive(rule)}
								class="px-2 py-1 rounded border border-border bg-surface text-[11px] font-medium text-ink-primary hover:bg-surface-hover transition-colors"
							>
								{rule.isActive ? 'Enabled' : 'Paused'}
							</button>
							<button
								type="button"
								data-tip-anchor={idx === 0 ? 'rules-apply' : undefined}
								disabled={busyId === rule.id}
								onclick={() => void handleApplyNow(rule)}
								class="px-2 py-1 rounded border border-border bg-surface text-[11px] font-medium text-emerald-700 dark:text-emerald-300 hover:bg-emerald-50 dark:hover:bg-emerald-500/10 transition-colors"
							>
								Apply Now
							</button>
							<button
								type="button"
								disabled={busyId === rule.id}
								onclick={() => {
									editingRule = rule;
									isModalOpen = true;
								}}
								class="px-2 py-1 rounded border text-[11px] transition-colors {rule.isOrphaned
									? 'border-amber-300 dark:border-amber-500/40 bg-amber-50 dark:bg-amber-500/15 font-semibold text-amber-800 dark:text-amber-200 hover:bg-amber-100'
									: 'border-border bg-surface text-ink-primary hover:bg-surface-hover'}"
							>
								{rule.isOrphaned ? 'Reassign' : 'Edit'}
							</button>
							<button
								type="button"
								disabled={busyId === rule.id}
								onclick={() => void handleDelete(rule)}
								class="px-2 py-1 rounded border border-rose-200 dark:border-rose-500/30 bg-surface text-[11px] text-rose-600 dark:text-rose-400 hover:bg-rose-50 dark:hover:bg-rose-500/10 transition-colors"
							>
								Delete
							</button>
						</div>
					{/if}
				</div>
			{/each}
		</div>
	{/if}
</div>

<RuleModal
	isOpen={isModalOpen}
	{editingRule}
	{categories}
	{incomes}
	{accounts}
	{privacyConnected}
	onClose={() => (isModalOpen = false)}
	onSaved={async ({ appliedCount }) => {
		await refreshRules();
		if (appliedCount > 0) {
			feedbackMsg = `Rule created and applied to ${appliedCount} existing transaction${appliedCount === 1 ? '' : 's'}.`;
		}
	}}
/>

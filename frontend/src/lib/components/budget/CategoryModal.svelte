<script lang="ts">
	import {
		createCategory,
		deleteCategory,
		updateCategory
	} from '$lib/api/budget';
	import type { CategoryBudget, RolloverMode, TargetCadence } from '$lib/types/budget';
	import type { AccountItem } from '$lib/types/transaction';
	import CategorySearchPicker from './CategorySearchPicker.svelte';

	interface Props {
		isOpen: boolean;
		editingCategory: CategoryBudget | null;
		allCategories: CategoryBudget[];
		accounts?: AccountItem[];
		availableGroups?: string[];
		defaultGroupName?: string;
		yearMonth?: string;
		privacyConnected?: boolean;
		onCreatePrivacyCard?: (category: CategoryBudget) => void;
		onClose: () => void;
		onSuccess: () => void;
	}

	let {
		isOpen,
		editingCategory,
		allCategories,
		accounts = [],
		availableGroups = [],
		defaultGroupName = 'Essentials',
		yearMonth,
		privacyConnected = false,
		onCreatePrivacyCard,
		onClose,
		onSuccess
	}: Props = $props();

	let name = $state('');
	let groupName = $state('');
	let monthlyBudget = $state('0.00');
	let itemKind = $state<'EXPENSE' | 'FUND'>('EXPENSE');
	let capAtGoal = $state(false);
	let sweepTargetCategoryId = $state<string>('');
	let heldInAccountId = $state<string>('');
	let targetCadence = $state<TargetCadence>('NONE');
	let targetAmount = $state('');
	let targetDate = $state('');
	let dueDay = $state<string | number | null>('');
	let startingBalance = $state('');
	let isEssential = $state(false);
	let budgetAlertEnabled = $state(true);
	let budgetAlertThresholdPct = $state('80');
	let isSubmitting = $state(false);
	let confirmOrphanDelete = $state(false);
	let errorMsg = $state('');

	let cashAccounts = $derived(
		accounts.filter((a) => a.type === 'checking' || a.type === 'savings' || a.type === 'cash')
	);

	$effect(() => {
		if (isOpen) {
			if (editingCategory) {
				name = editingCategory.name;
				groupName = editingCategory.groupName;
				monthlyBudget = editingCategory.originalPlanned.toFixed(2);
				itemKind = editingCategory.rolloverMode === 'SWEEP' ? 'EXPENSE' : 'FUND';
				capAtGoal = editingCategory.rolloverMode === 'TARGET_CAP';
				sweepTargetCategoryId = editingCategory.sweepTargetCategoryId ?? '';
				heldInAccountId = editingCategory.heldInAccountId ?? '';
				targetCadence = editingCategory.targetCadence ?? 'NONE';
				targetAmount =
					editingCategory.targetAmount != null ? editingCategory.targetAmount.toFixed(2) : '';
				targetDate = editingCategory.targetDate ?? '';
				const parsedDay =
					editingCategory.rolloverMode === 'SWEEP' && editingCategory.targetDate
						? Number(editingCategory.targetDate.slice(8, 10))
						: NaN;
				dueDay =
					Number.isInteger(parsedDay) && parsedDay >= 1 && parsedDay <= 31 ? String(parsedDay) : '';
				startingBalance =
					editingCategory.carryoverBalance != null
						? editingCategory.carryoverBalance.toFixed(2)
						: '0.00';
				isEssential = Boolean(editingCategory.isEssential);
				budgetAlertEnabled = editingCategory.budgetAlertEnabled ?? true;
				budgetAlertThresholdPct = String(editingCategory.budgetAlertThresholdPct ?? 80);
			} else {
				name = '';
				groupName = defaultGroupName?.trim() || 'Essentials';
				monthlyBudget = '0.00';
				itemKind = 'EXPENSE';
				capAtGoal = false;
				sweepTargetCategoryId = '';
				heldInAccountId = '';
				targetCadence = 'NONE';
				targetAmount = '';
				targetDate = '';
				dueDay = '';
				startingBalance = '';
				isEssential = defaultGroupName?.trim().toLowerCase() === 'essentials';
				budgetAlertEnabled = true;
				budgetAlertThresholdPct = '80';
			}
			confirmOrphanDelete = false;
			errorMsg = '';
		}
	});

	let sweepCandidates = $derived(
		allCategories.filter((c) => !editingCategory || c.id !== editingCategory.id)
	);

	let groupOptions = $derived.by(() => {
		const seen = new Set<string>();
		const out: string[] = [];
		for (const g of [...availableGroups, groupName, defaultGroupName]) {
			const trimmed = g?.trim();
			if (trimmed && !seen.has(trimmed)) {
				seen.add(trimmed);
				out.push(trimmed);
			}
		}
		return out;
	});

	let resolvedRolloverMode = $derived<RolloverMode>(
		itemKind === 'EXPENSE'
			? 'SWEEP'
			: capAtGoal && Number(targetAmount) > 0
				? 'TARGET_CAP'
				: 'ROLLOVER_BALANCE'
	);

	async function handleSubmit(e: SubmitEvent) {
		e.preventDefault();
		isSubmitting = true;
		errorMsg = '';

		const plannedVal = Number(monthlyBudget) || 0;
		const nextSortOrder =
			editingCategory?.sortOrder ??
			Math.max(-1, ...allCategories.map((c) => c.sortOrder)) + 1;
		const startingStr = String(startingBalance ?? '').trim();
		const parsedStarting = startingStr === '' ? null : Number(startingStr);
		if (parsedStarting !== null && (!Number.isFinite(parsedStarting) || parsedStarting < 0)) {
			errorMsg = 'Starting balance must be 0 or greater.';
			isSubmitting = false;
			return;
		}

		let monthlyDueDate: string | null = null;
		const dueDayStr = String(dueDay ?? '').trim();
		if (itemKind === 'EXPENSE' && dueDayStr !== '') {
			const parsedDay = Number(dueDayStr);
			if (!Number.isInteger(parsedDay) || parsedDay < 1 || parsedDay > 31) {
				errorMsg = 'Due day must be a whole number between 1 and 31.';
				isSubmitting = false;
				return;
			}
			monthlyDueDate = `2000-01-${String(parsedDay).padStart(2, '0')}`;
		}

		const parsedThreshold = Number(budgetAlertThresholdPct);
		if (!Number.isInteger(parsedThreshold) || parsedThreshold < 1 || parsedThreshold > 200) {
			errorMsg = 'Budget alert threshold must be a whole percentage between 1 and 200.';
			isSubmitting = false;
			return;
		}

		const payload = {
			name: name.trim(),
			group_name: groupName.trim(),
			monthly_budget: plannedVal,
			rollover_mode: resolvedRolloverMode,
			sweep_target_category_id:
				resolvedRolloverMode === 'SWEEP' && sweepTargetCategoryId ? sweepTargetCategoryId : null,
			held_in_account_id: itemKind === 'FUND' && heldInAccountId ? heldInAccountId : null,
			target_cadence:
				itemKind === 'FUND' ? targetCadence : monthlyDueDate ? ('MONTHLY' as TargetCadence) : 'NONE',
			target_amount: itemKind === 'FUND' && targetAmount ? Number(targetAmount) : null,
			target_date: itemKind === 'FUND' ? (targetDate ? targetDate : null) : monthlyDueDate,
			sort_order: nextSortOrder,
			is_essential: isEssential,
			budget_alert_enabled: budgetAlertEnabled,
			budget_alert_threshold_pct: parsedThreshold,
			...(yearMonth ? { year_month: yearMonth } : {}),
			...(itemKind === 'FUND' && parsedStarting !== null
				? {
						starting_balance: Math.round(parsedStarting * 100) / 100
					}
				: {})
		};

		try {
			if (editingCategory) {
				await updateCategory(editingCategory.id, payload);
			} else {
				await createCategory(payload);
			}
			onSuccess();
		} catch (err: any) {
			errorMsg = err?.message || 'Failed to save category.';
		} finally {
			isSubmitting = false;
		}
	}

	async function handleDelete() {
		if (!editingCategory) return;
		if ((editingCategory.linkedRuleCount ?? 0) > 0 && !confirmOrphanDelete) {
			confirmOrphanDelete = true;
			return;
		}
		isSubmitting = true;
		errorMsg = '';
		try {
			await deleteCategory(editingCategory.id, yearMonth);
			onSuccess();
		} catch (err: any) {
			errorMsg = err?.message || 'Failed to delete category.';
		} finally {
			isSubmitting = false;
		}
	}

	function handleKeydown(e: KeyboardEvent) {
		if (isOpen && e.key === 'Escape' && !isSubmitting) {
			e.preventDefault();
			onClose();
		}
	}
</script>

<svelte:window onkeydown={handleKeydown} />

{#if isOpen}
	<div class="fixed inset-0 z-50 flex items-center justify-center p-4">
		<button
			type="button"
			tabindex="-1"
			aria-label="Close category modal"
			onclick={() => {
				if (!isSubmitting) onClose();
			}}
			class="fixed inset-0 bg-black/50 backdrop-blur-xs"
		></button>

		<div
			role="dialog"
			aria-modal="true"
			class="relative z-10 w-full max-w-md rounded-2xl border border-border bg-surface text-ink-primary p-6 shadow-2xl max-h-[90dvh] overflow-y-auto"
		>
			<div class="flex items-center justify-between border-b border-border pb-3">
				<h2 class="text-base font-semibold text-ink-primary">
					{editingCategory ? 'Edit Budget Item' : 'New Budget Item'}
				</h2>
				<button
					type="button"
					onclick={onClose}
					class="rounded-lg p-2 text-ink-muted hover:bg-surface-hover hover:text-ink-primary transition-colors"
				>
					✕
				</button>
			</div>

			<form onsubmit={handleSubmit} class="mt-4 space-y-3.5">
				<div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
					<div>
						<label for="cat-name" class="block text-xs font-medium text-ink-secondary mb-1">
							Item Name
						</label>
						<input
							id="cat-name"
							type="text"
							bind:value={name}
							required
							class="w-full rounded-lg border border-border bg-canvas px-3 py-2 text-base sm:text-sm text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
						/>
					</div>
					<div>
						<label for="cat-group" class="block text-xs font-medium text-ink-secondary mb-1">
							Category
						</label>
						{#if groupOptions.length > 0}
							<select
								id="cat-group"
								bind:value={groupName}
								required
								class="w-full rounded-lg border border-border bg-canvas px-3 py-2 text-base sm:text-sm text-ink-primary focus:border-accent-pop focus:outline-none"
							>
								{#each groupOptions as grp (grp)}
									<option value={grp}>{grp}</option>
								{/each}
							</select>
						{:else}
							<input
								id="cat-group"
								type="text"
								bind:value={groupName}
								required
								class="w-full rounded-lg border border-border bg-canvas px-3 py-2 text-base sm:text-sm text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
							/>
						{/if}
					</div>
				</div>

				<!-- Type Switch: Monthly Expense vs Fund / Savings Bucket -->
				<div class="space-y-1.5">
					<span class="block text-xs font-medium text-ink-secondary">Budget Type</span>
					<div class="grid grid-cols-2 gap-1.5 rounded-xl border border-border bg-subtle p-1">
						<button
							type="button"
							data-testid="cat-kind-expense"
							onclick={() => (itemKind = 'EXPENSE')}
							class="rounded-lg px-3 py-1.5 text-xs font-semibold transition-colors {itemKind === 'EXPENSE'
								? 'bg-surface text-ink-primary shadow-xs border border-border'
								: 'text-ink-secondary hover:text-ink-primary'}"
						>
							Monthly Expense
						</button>
						<button
							type="button"
							data-testid="cat-kind-fund"
							onclick={() => (itemKind = 'FUND')}
							class="rounded-lg px-3 py-1.5 text-xs font-semibold transition-colors {itemKind === 'FUND'
								? 'bg-surface text-accent-pop shadow-xs border border-accent-pop/30'
								: 'text-ink-secondary hover:text-ink-primary'}"
						>
							Fund / Savings Bucket
						</button>
					</div>
					<p class="text-[11px] text-ink-muted">
						{#if itemKind === 'EXPENSE'}
							Resets each month — unspent funds return to Ready to Assign (or sweep to a chosen bucket).
						{:else}
							Carries a running balance month to month — reserve money here and spend from it anytime.
						{/if}
					</p>
				</div>

				<div class="grid {itemKind === 'FUND' ? 'grid-cols-2' : 'grid-cols-1'} gap-3">
					<div>
						<label for="cat-budget" class="block text-xs font-medium text-ink-secondary mb-1">
							{itemKind === 'FUND' ? 'Monthly Contribution ($)' : 'Monthly Budget ($)'}
						</label>
						<input
							id="cat-budget"
							type="number"
							step="0.01"
							min="0"
							bind:value={monthlyBudget}
							required
							class="w-full rounded-lg border border-border bg-canvas px-3 py-2 text-base sm:text-sm text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
						/>
					</div>

					{#if itemKind === 'FUND'}
						<div>
							<label for="cat-starting-balance" class="block text-xs font-medium text-ink-secondary mb-1">
								{editingCategory ? 'Prior Saved Balance ($)' : 'Starting Balance ($)'}
							</label>
							<input
								id="cat-starting-balance"
								type="number"
								step="0.01"
								min="0"
								placeholder="0.00"
								bind:value={startingBalance}
								class="w-full rounded-lg border border-border bg-canvas px-3 py-2 text-base sm:text-sm text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
							/>
						</div>
					{/if}
				</div>

				{#if itemKind === 'EXPENSE' && sweepCandidates.length > 0}
					<div>
						<label for="cat-sweep-target" class="flex items-center gap-1 text-xs font-medium text-ink-secondary mb-1">
							<span>Sweep Leftover To (optional)</span>
						</label>
						<CategorySearchPicker
							id="cat-sweep-target"
							categories={sweepCandidates}
							bind:value={sweepTargetCategoryId}
							ariaLabel="Sweep Leftover To (optional)"
							emptyOptionLabel="Ready to Assign"
							collapsible={true}
							testIdPrefix="cat-sweep-target"
						/>
					</div>
				{/if}

				{#if itemKind === 'EXPENSE'}
					<div>
						<label for="cat-due-day" class="block text-xs font-medium text-ink-secondary mb-1">
							Monthly Due Day (optional)
						</label>
						<input
							id="cat-due-day"
							type="number"
							min="1"
							max="31"
							step="1"
							bind:value={dueDay}
							placeholder="e.g. 15 for the 15th of each month"
							class="w-full rounded-lg border border-border bg-canvas px-3 py-2 text-base sm:text-sm text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
						/>
						<p class="mt-1 text-xs text-ink-muted">
							Shows a "Due" reminder pill until paid each month.
						</p>
					</div>
				{:else if itemKind === 'FUND'}
					<div>
						<label for="cat-held-account" class="block text-xs font-medium text-ink-secondary mb-1">
							Held in Account <span class="text-ink-muted font-normal">(optional)</span>
						</label>
						<select
							id="cat-held-account"
							bind:value={heldInAccountId}
							class="w-full rounded-lg border border-border bg-canvas px-3 py-2 text-base sm:text-sm text-ink-primary focus:border-accent-pop focus:outline-none"
						>
							<option value="">None (virtual bucket across all cash)</option>
							{#each cashAccounts as acct (acct.id)}
								<option value={acct.id}>{acct.name}</option>
							{/each}
						</select>
						<p class="mt-1 text-xs text-ink-muted">
							Track how much of a checking or savings account is reserved for this fund.
						</p>
					</div>

					<div class="grid grid-cols-1 sm:grid-cols-3 gap-2">
						<div>
							<label for="cat-cadence" class="block text-xs font-medium text-ink-secondary mb-1">
								Goal Cadence
							</label>
							<select
								id="cat-cadence"
								bind:value={targetCadence}
								class="w-full rounded-lg border border-border bg-canvas px-2.5 py-2 text-base sm:text-xs text-ink-primary focus:border-accent-pop focus:outline-none"
							>
								<option value="NONE">None</option>
								<option value="MONTHLY">Monthly</option>
								<option value="ANNUAL">Annual</option>
								<option value="TARGET_DATE">Target Date</option>
							</select>
						</div>
						<div>
							<label for="cat-target-amt" class="block text-xs font-medium text-ink-secondary mb-1">
								Goal Target ($)
							</label>
							<input
								id="cat-target-amt"
								type="number"
								step="0.01"
								min="0"
								bind:value={targetAmount}
								placeholder="Optional"
								class="w-full rounded-lg border border-border bg-canvas px-2.5 py-2 text-base sm:text-xs text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
							/>
						</div>
						<div>
							<label for="cat-target-date" class="block text-xs font-medium text-ink-secondary mb-1">
								Target Date
							</label>
							<input
								id="cat-target-date"
								type="date"
								bind:value={targetDate}
								class="w-full rounded-lg border border-border bg-canvas px-2.5 py-2 text-base sm:text-xs text-ink-primary focus:border-accent-pop focus:outline-none"
							/>
						</div>
					</div>
				{/if}

				{#if itemKind === 'FUND' && Number(targetAmount) > 0}
					<label
						for="cat-cap-at-goal"
						class="flex items-start gap-2 rounded-lg border border-border bg-subtle px-3 py-2 cursor-pointer"
					>
						<input
							id="cat-cap-at-goal"
							type="checkbox"
							bind:checked={capAtGoal}
							class="mt-0.5 rounded border-border bg-canvas accent-accent-pop"
						/>
						<span class="text-[11px] text-ink-secondary">
							<strong class="text-ink-primary">Cap balance at goal target</strong> — stop adding monthly contributions once the fund reaches ${Number(targetAmount).toFixed(2)}.
						</span>
					</label>
				{/if}

				<label
					for="cat-is-essential"
					class="flex items-start gap-2 rounded-lg border border-border bg-subtle px-3 py-2 cursor-pointer"
				>
					<input
						id="cat-is-essential"
						type="checkbox"
						bind:checked={isEssential}
						class="mt-0.5 rounded border-border bg-canvas accent-accent-pop"
					/>
					<span class="text-[11px] text-ink-secondary">
						<strong class="text-ink-primary">Count as Essential for Emergency Runway</strong> — include this category's monthly budget in your bare-bones monthly burn.
					</span>
				</label>

				<div class="rounded-lg border border-border bg-subtle px-3 py-2.5 space-y-2">
					<div class="flex items-center justify-between gap-3">
						<label for="cat-alert-enabled" class="flex items-center gap-2 cursor-pointer">
							<input
								id="cat-alert-enabled"
								type="checkbox"
								bind:checked={budgetAlertEnabled}
								class="rounded border-border bg-canvas accent-accent-pop"
							/>
							<span class="text-xs font-medium text-ink-primary">
								Budget limit notifications
							</span>
						</label>
						{#if budgetAlertEnabled}
							<div class="flex items-center gap-1.5">
								<label for="cat-alert-threshold" class="text-[11px] text-ink-secondary">
									Notify at
								</label>
								<input
									id="cat-alert-threshold"
									type="number"
									min="1"
									max="200"
									step="1"
									bind:value={budgetAlertThresholdPct}
									class="w-16 rounded-md border border-border bg-canvas px-2 py-1 text-xs text-ink-primary text-right focus:border-accent-pop focus:outline-none"
								/>
								<span class="text-[11px] text-ink-secondary">%</span>
							</div>
						{/if}
					</div>
					<p class="text-[11px] text-ink-muted">
						{#if budgetAlertEnabled}
							Send a push alert when spending reaches {budgetAlertThresholdPct || '80'}% of this category's budget.
						{:else}
							Push alerts for spending limits are disabled for this category.
						{/if}
					</p>
				</div>

				{#if confirmOrphanDelete && editingCategory && (editingCategory.linkedRuleCount ?? 0) > 0}
					<div
						data-testid="delete-orphan-rule-warning"
						class="rounded-lg border border-amber-300 dark:border-amber-500/40 bg-amber-50 dark:bg-amber-500/10 px-3 py-2 text-xs text-amber-800 dark:text-amber-200"
					>
						<strong>Heads up:</strong> {editingCategory.linkedRuleCount} categorization {editingCategory.linkedRuleCount === 1 ? 'rule points' : 'rules point'} to this category. Removing it from this month will leave {editingCategory.linkedRuleCount === 1 ? 'that rule' : 'those rules'} orphaned until reassigned. Click <strong>Confirm Delete</strong> to proceed.
					</div>
				{/if}

				{#if errorMsg}
					<p class="text-xs text-status-danger bg-status-danger-bg border border-status-danger/30 rounded-lg px-3 py-2">
						{errorMsg}
					</p>
				{/if}

				<div class="flex flex-wrap items-center justify-between gap-2 pt-3">
					{#if editingCategory}
						<div class="flex items-center gap-2">
							<button
								type="button"
								onclick={handleDelete}
								disabled={isSubmitting}
								class="rounded-lg border border-status-danger/40 px-3 py-2 text-xs font-medium text-status-danger hover:bg-status-danger-bg disabled:opacity-50 transition-colors"
							>
								{confirmOrphanDelete ? 'Confirm Delete' : 'Delete'}
							</button>
							{#if privacyConnected && onCreatePrivacyCard}
								<button
									type="button"
									onclick={() => {
										onClose();
										onCreatePrivacyCard?.(editingCategory);
									}}
									class="rounded-lg border border-border bg-subtle px-3 py-2 text-xs font-medium text-ink-secondary hover:bg-surface-hover hover:text-ink-primary transition-colors"
								>
									Create Privacy Card
								</button>
							{/if}
						</div>
					{:else}
						<div></div>
					{/if}

					<div class="flex items-center gap-2">
						<button
							type="button"
							onclick={onClose}
							class="rounded-lg border border-border bg-subtle px-3.5 py-2 text-xs font-medium text-ink-secondary hover:bg-surface-hover hover:text-ink-primary transition-colors"
						>
							Cancel
						</button>
						<button
							type="submit"
							disabled={isSubmitting}
							class="rounded-lg bg-accent-primary px-4 py-2 text-xs font-semibold text-accent-primary-text hover:opacity-90 disabled:opacity-50 transition-opacity"
						>
							{isSubmitting ? 'Saving...' : 'Save Item'}
						</button>
					</div>
				</div>
			</form>
		</div>
	</div>
{/if}

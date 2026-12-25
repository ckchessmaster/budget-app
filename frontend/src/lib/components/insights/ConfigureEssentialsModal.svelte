<script lang="ts">
	import { updateEssentialCategories } from '$lib/api/insights';
	import type { EssentialCategoryOption } from '$lib/types/insights';

	interface Props {
		isOpen: boolean;
		categories: EssentialCategoryOption[];
		onClose: () => void;
		onSaved: () => Promise<void> | void;
	}

	let { isOpen, categories, onClose, onSaved }: Props = $props();

	let selectedIds = $state<Set<string>>(new Set());
	let includedRunwayIds = $state<Set<string>>(new Set());
	let isSaving = $state(false);
	let errorMsg = $state('');

	// Non-SWEEP savings categories feed the emergency runway unless excluded.
	let savingsCategories = $derived(
		categories.filter((c) => (c.rolloverMode ?? '') !== 'SWEEP')
	);

	$effect(() => {
		if (isOpen) {
			selectedIds = new Set(categories.filter((c) => c.isEssential).map((c) => c.id));
			includedRunwayIds = new Set(
				savingsCategories.filter((c) => !c.excludeFromRunway).map((c) => c.id)
			);
			errorMsg = '';
		}
	});

	let groupedCategories = $derived.by(() => {
		const groups = new Map<string, EssentialCategoryOption[]>();
		for (const c of categories) {
			const key = c.groupName || 'Other';
			const list = groups.get(key) ?? [];
			list.push(c);
			groups.set(key, list);
		}
		return Array.from(groups.entries());
	});

	let bareBonesBurn = $derived.by(() => {
		let sum = 0;
		for (const c of categories) {
			if (selectedIds.has(c.id) && c.monthlyBudget > 0) {
				sum += c.monthlyBudget;
			}
		}
		return sum;
	});

	function toggleCategory(id: string) {
		const next = new Set(selectedIds);
		if (next.has(id)) {
			next.delete(id);
		} else {
			next.add(id);
		}
		selectedIds = next;
	}

	function toggleRunwayInclusion(id: string) {
		const next = new Set(includedRunwayIds);
		if (next.has(id)) {
			next.delete(id);
		} else {
			next.add(id);
		}
		includedRunwayIds = next;
	}

	async function handleSave() {
		isSaving = true;
		errorMsg = '';
		try {
			const excludedRunwayIds = savingsCategories
				.filter((c) => !includedRunwayIds.has(c.id))
				.map((c) => c.id);
			await updateEssentialCategories(Array.from(selectedIds), excludedRunwayIds);
			await onSaved();
			onClose();
		} catch (err: any) {
			errorMsg = err?.message || 'Failed to save essential categories.';
		} finally {
			isSaving = false;
		}
	}

	function handleKeydown(e: KeyboardEvent) {
		if (isOpen && e.key === 'Escape' && !isSaving) {
			e.preventDefault();
			onClose();
		}
	}

	function fmtMoney(n: number): string {
		return `$${n.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`;
	}
</script>

<svelte:window onkeydown={handleKeydown} />

{#if isOpen}
	<div class="fixed inset-0 z-50 flex items-center justify-center p-4">
		<button
			type="button"
			tabindex="-1"
			aria-label="Close configure essentials modal"
			onclick={() => {
				if (!isSaving) onClose();
			}}
			class="fixed inset-0 bg-black/50 backdrop-blur-xs"
		></button>

		<div
			role="dialog"
			aria-modal="true"
			aria-labelledby="configure-essentials-title"
			data-testid="configure-essentials-modal"
			class="relative z-10 w-full max-w-lg rounded-2xl border border-border bg-surface text-ink-primary p-6 shadow-2xl max-h-[90dvh] flex flex-col gap-4"
		>
			<div class="flex items-start justify-between gap-3 border-b border-border pb-3">
				<div>
					<h2 id="configure-essentials-title" class="text-base font-semibold text-ink-primary">
						Configure Essential Categories
					</h2>
					<p class="text-xs text-ink-secondary mt-0.5">
						Select categories that represent your bare-bones monthly survival expenses.
					</p>
				</div>
				<button
					type="button"
					aria-label="Close"
					onclick={() => {
						if (!isSaving) onClose();
					}}
					class="rounded-lg p-1 text-ink-muted hover:text-ink-primary hover:bg-surface-hover transition-colors"
				>
					✕
				</button>
			</div>

			<div class="flex items-center justify-between rounded-xl border border-border bg-subtle px-3.5 py-2.5 text-xs">
				<span class="font-medium text-ink-secondary">
					Bare-Bones Monthly Burn ({selectedIds.size} {selectedIds.size === 1 ? 'category' : 'categories'})
				</span>
				<span data-testid="modal-bare-bones-total" class="font-bold text-ink-primary tabular-nums">
					{fmtMoney(bareBonesBurn)}
				</span>
			</div>

			<div class="overflow-y-auto space-y-4 pr-1 max-h-[45dvh]">
				{#if categories.length === 0}
					<p class="text-xs text-ink-muted py-4 text-center">
						No budget categories found in this workspace yet.
					</p>
				{:else}
					{#each groupedCategories as [groupName, items] (groupName)}
						<div class="space-y-1.5">
							<h3 class="text-[11px] font-semibold uppercase tracking-wider text-ink-muted">
								{groupName}
							</h3>
							<div class="divide-y divide-border/70 rounded-xl border border-border bg-canvas">
								{#each items as cat (cat.id)}
									<label
										class="flex items-center justify-between gap-3 px-3 py-2 cursor-pointer hover:bg-surface-hover/60 transition-colors"
									>
										<div class="flex items-center gap-2.5 min-w-0">
											<input
												type="checkbox"
												checked={selectedIds.has(cat.id)}
												onchange={() => toggleCategory(cat.id)}
												class="rounded border-border bg-surface accent-accent-pop"
											/>
											<span class="text-xs font-medium text-ink-primary truncate">
												{cat.name}
											</span>
										</div>
										<span class="text-xs text-ink-secondary tabular-nums shrink-0">
											{fmtMoney(cat.monthlyBudget)}/mo
										</span>
									</label>
								{/each}
							</div>
						</div>
					{/each}
				{/if}

				{#if savingsCategories.length > 0}
					<div class="space-y-1.5 pt-2 border-t border-border">
						<h3 class="text-[11px] font-semibold uppercase tracking-wider text-ink-muted">
							Savings Funds Included in Runway
						</h3>
						<p class="text-[11px] text-ink-secondary">
							All savings categories count toward your emergency runway. Uncheck any you want to
							exclude (for example, taxes or a vacation fund).
						</p>
						<div class="divide-y divide-border/70 rounded-xl border border-border bg-canvas">
							{#each savingsCategories as cat (cat.id)}
								<label
									class="flex items-center justify-between gap-3 px-3 py-2 cursor-pointer hover:bg-surface-hover/60 transition-colors"
								>
									<div class="flex items-center gap-2.5 min-w-0">
										<input
											type="checkbox"
											data-testid={`runway-include-${cat.id}`}
											checked={includedRunwayIds.has(cat.id)}
											onchange={() => toggleRunwayInclusion(cat.id)}
											class="rounded border-border bg-surface accent-accent-pop"
										/>
										<span class="text-xs font-medium text-ink-primary truncate">
											{cat.name}
										</span>
									</div>
									<span class="text-xs text-ink-secondary tabular-nums shrink-0">
										{fmtMoney(cat.monthlyBudget)}/mo
									</span>
								</label>
							{/each}
						</div>
					</div>
				{/if}
			</div>

			{#if errorMsg}
				<p class="text-xs text-status-danger bg-status-danger-bg border border-status-danger/30 rounded-lg px-3 py-2">
					{errorMsg}
				</p>
			{/if}

			<div class="flex items-center justify-end gap-2 pt-2 border-t border-border">
				<button
					type="button"
					onclick={onClose}
					disabled={isSaving}
					class="rounded-lg border border-border bg-subtle px-3.5 py-2 text-xs font-medium text-ink-secondary hover:bg-surface-hover hover:text-ink-primary transition-colors"
				>
					Cancel
				</button>
				<button
					type="button"
					data-testid="save-essentials-btn"
					onclick={handleSave}
					disabled={isSaving}
					class="rounded-lg bg-accent-primary px-4 py-2 text-xs font-semibold text-accent-primary-text hover:opacity-90 disabled:opacity-50 transition-opacity"
				>
					{isSaving ? 'Saving...' : 'Save Essentials'}
				</button>
			</div>
		</div>
	</div>
{/if}

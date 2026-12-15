<script lang="ts">
	import type { PlanDriftSummary } from '$lib/types/insights';

	interface Props {
		planDrift: PlanDriftSummary;
	}

	let { planDrift }: Props = $props();

	type DriftFilter = 'all' | 'chronic' | 'donors';
	let activeFilter = $state<DriftFilter>('all');

	function fmtMoney(n: number): string {
		const abs = Math.abs(n).toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		});
		return n < -0.005 ? `-$${abs}` : `$${abs}`;
	}

	function fmtSignedMoney(n: number): string {
		const abs = Math.abs(n).toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		});
		if (n > 0.005) return `+$${abs}`;
		if (n < -0.005) return `-$${abs}`;
		return `$${abs}`;
	}

	function fmtCalloutMoney(n: number): string {
		const isWhole = Math.abs(n - Math.round(n)) < 0.005;
		const abs = Math.abs(n).toLocaleString('en-US', {
			minimumFractionDigits: isWhole ? 0 : 2,
			maximumFractionDigits: isWhole ? 0 : 2
		});
		return `+$${abs}`;
	}

	let filteredCategories = $derived.by(() => {
		switch (activeFilter) {
			case 'chronic':
				return planDrift.categories.filter((c) => c.isChronicDrift);
			case 'donors':
				return planDrift.categories.filter((c) => c.isDonor);
			default:
				return planDrift.categories;
		}
	});
</script>

<section
	aria-label="Plan vs. reality drift"
	data-testid="plan-drift-section"
	class="rounded-2xl border border-border bg-surface p-4 sm:p-5 shadow-xs space-y-4"
>
	<div class="flex flex-wrap items-center justify-between gap-3">
		<div class="space-y-1">
			<h2 class="text-base font-semibold text-ink-primary">Plan-vs.-Reality Drift</h2>
			<div class="flex flex-wrap items-center gap-2 text-xs text-ink-secondary tabular-nums">
				<span class="inline-flex items-center gap-1 rounded-full bg-subtle px-2.5 py-0.5">
					Total Reallocated
					<strong class="text-ink-primary">{fmtMoney(planDrift.totalReallocated)}</strong>
				</span>
				<span class="inline-flex items-center gap-1 rounded-full bg-subtle px-2.5 py-0.5">
					Chronic Categories
					<strong
						class={planDrift.chronicCount > 0 ? 'text-status-warn' : 'text-ink-primary'}
					>
						{planDrift.chronicCount}
					</strong>
				</span>
				<span class="inline-flex items-center gap-1 rounded-full bg-subtle px-2.5 py-0.5">
					Timeframe
					<strong class="text-ink-primary">
						{planDrift.monthCount} {planDrift.monthCount === 1 ? 'month' : 'months'}
					</strong>
				</span>
			</div>
		</div>

		<div
			role="group"
			aria-label="Filter drift categories"
			class="inline-flex items-center gap-1 rounded-xl bg-subtle p-1 text-xs font-medium"
		>
			<button
				type="button"
				data-testid="drift-filter-all"
				aria-pressed={activeFilter === 'all'}
				onclick={() => (activeFilter = 'all')}
				class="rounded-lg px-2.5 py-1 transition-colors {activeFilter === 'all'
					? 'bg-surface text-ink-primary shadow-xs font-semibold'
					: 'text-ink-secondary hover:text-ink-primary'}"
			>
				All ({planDrift.categories.length})
			</button>
			<button
				type="button"
				data-testid="drift-filter-chronic"
				aria-pressed={activeFilter === 'chronic'}
				onclick={() => (activeFilter = 'chronic')}
				class="rounded-lg px-2.5 py-1 transition-colors {activeFilter === 'chronic'
					? 'bg-surface text-ink-primary shadow-xs font-semibold'
					: 'text-ink-secondary hover:text-ink-primary'}"
			>
				Chronic Drift ({planDrift.chronicCount})
			</button>
			<button
				type="button"
				data-testid="drift-filter-donors"
				aria-pressed={activeFilter === 'donors'}
				onclick={() => (activeFilter = 'donors')}
				class="rounded-lg px-2.5 py-1 transition-colors {activeFilter === 'donors'
					? 'bg-surface text-ink-primary shadow-xs font-semibold'
					: 'text-ink-secondary hover:text-ink-primary'}"
			>
				Donors ({planDrift.donorCount})
			</button>
		</div>
	</div>

	{#if planDrift.callouts.length > 0}
		<div
			data-testid="chronic-drift-callouts"
			class="grid grid-cols-1 md:grid-cols-2 gap-2.5"
		>
			{#each planDrift.callouts as callout (callout.categoryId)}
				<div
					data-testid="chronic-callout-{callout.categoryId}"
					class="rounded-xl border border-status-warn/35 bg-status-warn-bg/60 px-3.5 py-2.5 flex items-start justify-between gap-3"
				>
					<div class="space-y-0.5 min-w-0">
						<p class="text-xs text-ink-primary leading-relaxed">
							<strong class="font-semibold">{callout.categoryName}</strong> exceeded original plan in
							{callout.exceededMonths} of {callout.budgetedMonths} months by an average of
							<strong class="font-semibold text-status-warn tabular-nums">
								{fmtCalloutMoney(callout.avgMonthlyOverage)}/mo
							</strong>
						</p>
						{#if callout.groupName}
							<p class="text-[11px] text-ink-secondary truncate">{callout.groupName}</p>
						{/if}
					</div>
					<span
						class="shrink-0 inline-flex items-center rounded-full px-2 py-0.5 text-[11px] font-semibold tabular-nums {callout.netDriftDelta > 0.005
							? 'bg-status-warn-bg text-status-warn border border-status-warn/30'
							: 'bg-surface text-ink-secondary border border-border'}"
					>
						{fmtSignedMoney(callout.netDriftDelta)}
					</span>
				</div>
			{/each}
		</div>
	{/if}

	{#if planDrift.categories.length === 0}
		<div
			data-testid="plan-drift-empty"
			class="rounded-xl border border-dashed border-border bg-subtle/40 px-4 py-8 text-center text-xs text-ink-secondary"
		>
			No category budgets, reallocations, or spending activity found in this timeframe.
		</div>
	{:else if filteredCategories.length === 0}
		<div
			data-testid="plan-drift-filter-empty"
			class="rounded-xl border border-dashed border-border bg-subtle/40 px-4 py-8 text-center text-xs text-ink-secondary"
		>
			No categories match the selected filter in this timeframe.
		</div>
	{:else}
		<div class="overflow-x-auto">
			<table data-testid="plan-drift-table" class="w-full text-left border-collapse text-xs">
				<thead>
					<tr class="border-b border-border text-[11px] font-semibold uppercase tracking-wide text-ink-muted">
						<th class="py-2 pr-3">Category</th>
						<th class="py-2 px-3 text-right">Original Planned</th>
						<th class="py-2 px-3 text-right">Effective Target</th>
						<th class="py-2 px-3 text-right">Actual Spent</th>
						<th class="py-2 pl-3 text-right">Net Drift Delta</th>
					</tr>
				</thead>
				<tbody class="divide-y divide-border/70 tabular-nums">
					{#each filteredCategories as row (row.categoryId)}
						{@const hasDrift = Math.abs(row.netDriftDelta) >= 0.005}
						{@const overEffective = row.actualSpent > row.effectiveTarget + 0.005}
						{@const overOriginal = row.actualSpent > row.originalPlanned + 0.005}
						<tr data-testid="plan-drift-row-{row.categoryId}" class="hover:bg-subtle/40 transition-colors">
							<td class="py-2.5 pr-3">
								<div class="flex flex-wrap items-center gap-1.5">
									<span class="font-medium text-ink-primary">{row.categoryName}</span>
									{#if row.isChronicDrift}
										<span
											class="inline-flex items-center rounded-full bg-status-warn-bg text-status-warn px-2 py-0.5 text-[10px] font-semibold"
										>
											Chronic ({row.exceededMonths}/{row.budgetedMonths})
										</span>
									{/if}
									{#if row.isDonor}
										<span
											class="inline-flex items-center rounded-full bg-status-good-bg text-status-good px-2 py-0.5 text-[10px] font-semibold"
										>
											Donor
										</span>
									{/if}
								</div>
								{#if row.groupName}
									<p class="text-[11px] text-ink-muted">{row.groupName}</p>
								{/if}
							</td>
							<td class="py-2.5 px-3 text-right font-medium text-ink-secondary">
								{fmtMoney(row.originalPlanned)}
							</td>
							<td
								class="py-2.5 px-3 text-right font-semibold {hasDrift
									? 'text-ink-primary'
									: 'text-ink-secondary'}"
							>
								{fmtMoney(row.effectiveTarget)}
							</td>
							<td
								class="py-2.5 px-3 text-right font-semibold {overEffective
									? 'text-status-danger'
									: overOriginal
										? 'text-status-warn'
										: 'text-ink-primary'}"
							>
								{fmtMoney(row.actualSpent)}
							</td>
							<td class="py-2.5 pl-3 text-right">
								<span
									class="inline-flex items-center rounded-full px-2 py-0.5 text-[11px] font-semibold {row.netDriftDelta > 0.005
										? 'bg-status-warn-bg text-status-warn'
										: row.netDriftDelta < -0.005
											? 'bg-status-good-bg text-status-good'
											: 'bg-subtle text-ink-secondary'}"
								>
									{fmtSignedMoney(row.netDriftDelta)}
								</span>
							</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
	{/if}
</section>

<script lang="ts">
	import type { MerchantSpendSummary } from '$lib/types/insights';

	interface Props {
		merchantSpend: MerchantSpendSummary;
	}

	let { merchantSpend }: Props = $props();

	let showAll = $state(false);
	let expandedKeys = $state<Record<string, boolean>>({});

	function fmtMoney(n: number): string {
		const abs = Math.abs(n).toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		});
		return n < -0.005 ? `-$${abs}` : `$${abs}`;
	}

	function toggleExpand(key: string) {
		expandedKeys = {
			...expandedKeys,
			[key]: !expandedKeys[key]
		};
	}

	let visibleMerchants = $derived(
		showAll ? merchantSpend.merchants : merchantSpend.merchants.slice(0, 10)
	);
</script>

<section
	aria-label="Top merchants"
	data-testid="top-merchants-section"
	class="rounded-2xl border border-border bg-surface p-4 sm:p-5 shadow-xs space-y-4"
>
	<div class="flex flex-wrap items-center justify-between gap-3">
		<div class="space-y-1">
			<h2 class="text-base font-semibold text-ink-primary">Top Merchants</h2>
			<div class="flex flex-wrap items-center gap-2 text-xs text-ink-secondary tabular-nums">
				<span class="inline-flex items-center gap-1 rounded-full bg-subtle px-2.5 py-0.5">
					Total Spend
					<strong class="text-ink-primary">{fmtMoney(merchantSpend.totalSpend)}</strong>
				</span>
				<span class="inline-flex items-center gap-1 rounded-full bg-subtle px-2.5 py-0.5">
					Merchants
					<strong class="text-ink-primary">{merchantSpend.totalMerchantCount}</strong>
				</span>
				{#if merchantSpend.splitPurchaseCount > 0}
					<span class="inline-flex items-center gap-1 rounded-full bg-subtle px-2.5 py-0.5">
						Split Purchases
						<strong class="text-ink-primary">{merchantSpend.splitPurchaseCount}</strong>
					</span>
				{/if}
			</div>
		</div>

		{#if merchantSpend.merchants.length > 10}
			<button
				type="button"
				data-testid="merchants-show-more-btn"
				onclick={() => (showAll = !showAll)}
				class="rounded-xl border border-border bg-surface px-3 py-1.5 text-xs font-semibold text-ink-primary hover:bg-subtle transition-colors"
			>
				{showAll
					? 'Show top 10'
					: `Show all ${merchantSpend.merchants.length} merchants`}
			</button>
		{/if}
	</div>

	{#if merchantSpend.merchants.length === 0}
		<div
			data-testid="top-merchants-empty"
			class="rounded-xl border border-dashed border-border bg-subtle/40 px-4 py-8 text-center text-xs text-ink-secondary"
		>
			No on-budget merchant spending found in this timeframe.
		</div>
	{:else}
		<div class="overflow-x-auto">
			<table data-testid="top-merchants-table" class="w-full text-left border-collapse text-xs">
				<thead>
					<tr class="border-b border-border text-[11px] font-semibold uppercase tracking-wide text-ink-muted">
						<th class="py-2 pr-2 w-10">Rank</th>
						<th class="py-2 px-3">Merchant</th>
						<th class="py-2 px-3 text-right">Total Spend</th>
						<th class="py-2 px-3 text-right">Transactions</th>
						<th class="py-2 px-3 text-right">Avg / Purchase</th>
						<th class="py-2 pl-2 w-24 text-right">Breakdown</th>
					</tr>
				</thead>
				<tbody class="divide-y divide-border/70 tabular-nums">
					{#each visibleMerchants as merchant, idx (merchant.merchantKey)}
						{@const isExpanded = Boolean(expandedKeys[merchant.merchantKey])}
						<tr
							data-testid="merchant-row-{merchant.merchantKey}"
							class="hover:bg-subtle/40 transition-colors"
						>
							<td class="py-2.5 pr-2 font-semibold text-ink-muted">#{idx + 1}</td>
							<td class="py-2.5 px-3">
								<div class="flex flex-wrap items-center gap-1.5">
									<span class="font-medium text-ink-primary">{merchant.merchantName}</span>
									{#if merchant.splitTransactionCount > 0}
										<span
											class="inline-flex items-center rounded-full bg-subtle text-ink-secondary px-2 py-0.5 text-[10px] font-semibold"
										>
											{merchant.splitTransactionCount} split
										</span>
									{/if}
									{#if merchant.receiptSplitCount > 0}
										<span
											class="inline-flex items-center rounded-full bg-status-good-bg text-status-good px-2 py-0.5 text-[10px] font-semibold"
										>
											Receipt split
										</span>
									{/if}
								</div>
							</td>
							<td class="py-2.5 px-3 text-right font-semibold text-ink-primary">
								{fmtMoney(merchant.totalSpend)}
							</td>
							<td class="py-2.5 px-3 text-right text-ink-secondary">
								{merchant.transactionCount}
							</td>
							<td class="py-2.5 px-3 text-right text-ink-secondary">
								{fmtMoney(merchant.avgTransactionAmount)}
							</td>
							<td class="py-2.5 pl-2 text-right">
								{#if merchant.isExpandable}
									<button
										type="button"
										data-testid="merchant-expand-{merchant.merchantKey}"
										aria-expanded={isExpanded}
										onclick={() => toggleExpand(merchant.merchantKey)}
										class="inline-flex items-center gap-1 rounded-lg border border-border bg-surface px-2 py-1 text-[11px] font-semibold text-ink-primary hover:bg-subtle transition-colors"
									>
										<span>{isExpanded ? 'Hide' : 'Splits'}</span>
										<span aria-hidden="true">{isExpanded ? '▴' : '▾'}</span>
									</button>
								{:else if merchant.categoryBreakdown.length === 1}
									<span class="text-[11px] text-ink-muted">
										{merchant.categoryBreakdown[0].categoryName}
									</span>
								{/if}
							</td>
						</tr>

						{#if merchant.isExpandable && isExpanded}
							<tr data-testid="merchant-breakdown-{merchant.merchantKey}" class="bg-subtle/35">
								<td colspan="6" class="px-4 py-3">
									<div class="space-y-2.5">
										<div class="flex flex-wrap items-center justify-between gap-2">
											<span class="text-[11px] font-semibold uppercase tracking-wide text-ink-muted">
												Category Breakdown
											</span>
											{#if merchant.splitTransactionCount > 0}
												<span class="text-[11px] text-ink-secondary">
													Includes {merchant.splitTransactionCount} split
													{merchant.splitTransactionCount === 1 ? 'purchase' : 'purchases'}{#if merchant.receiptSplitCount > 0} ({merchant.receiptSplitCount} from receipt parsing){/if} — counted once per purchase above
												</span>
											{/if}
										</div>
										<div class="space-y-1.5">
											{#each merchant.categoryBreakdown as slice (slice.categoryId ?? slice.categoryName)}
												<div class="grid grid-cols-12 items-center gap-2 text-xs">
													<div class="col-span-5 sm:col-span-4 truncate">
														<span class="font-medium text-ink-primary">
															{slice.categoryName}
														</span>
														{#if slice.groupName}
															<span class="text-[11px] text-ink-muted ml-1">
																· {slice.groupName}
															</span>
														{/if}
													</div>
													<div class="col-span-4 sm:col-span-5">
														<div class="h-1.5 w-full rounded-full bg-border/60 overflow-hidden">
															<div
																class="h-full rounded-full bg-accent-primary"
																style="width: {Math.max(0, Math.min(100, slice.sharePct))}%"
															></div>
														</div>
													</div>
													<div class="col-span-3 text-right tabular-nums">
														<span class="font-semibold text-ink-primary">
															{fmtMoney(slice.amount)}
														</span>
														<span class="text-[11px] text-ink-muted ml-1">
															({slice.sharePct.toFixed(1)}%)
														</span>
													</div>
												</div>
											{/each}
										</div>
									</div>
								</td>
							</tr>
						{/if}
					{/each}
				</tbody>
			</table>
		</div>
	{/if}
</section>

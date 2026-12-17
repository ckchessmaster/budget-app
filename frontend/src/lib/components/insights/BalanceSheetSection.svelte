<script lang="ts">
	import { updateManualBalanceItem } from '$lib/api/insights';
	import type {
		BalanceSheetResponse,
		ManualAssetRow,
		ManualBalanceCategory,
		ManualLiabilityRow
	} from '$lib/types/insights';
	import type { EditableManualItem } from './ManualBalanceItemModal.svelte';

	interface Props {
		balanceSheet: BalanceSheetResponse;
		canEdit?: boolean;
		onAddManualItem: () => void;
		onEditManualItem: (target: EditableManualItem) => void;
		onUpdated: () => Promise<void> | void;
	}

	let {
		balanceSheet,
		canEdit = true,
		onAddManualItem,
		onEditManualItem,
		onUpdated
	}: Props = $props();

	let inlineItemId = $state<string | null>(null);
	let inlineValueStr = $state('');
	let inlineSaving = $state(false);
	let inlineError = $state('');

	function fmtMoney(n: number): string {
		const abs = Math.abs(n).toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		});
		return n < -0.005 ? `-$${abs}` : `$${abs}`;
	}

	function categoryLabel(cat: ManualBalanceCategory): string {
		switch (cat) {
			case 'REAL_ESTATE':
				return 'Real Estate';
			case 'VEHICLE':
				return 'Vehicle';
			case 'OTHER_ASSET':
				return 'Other Asset';
			case 'OTHER_LIABILITY':
				return 'Other Liability';
		}
	}

	function providerLabel(provider: string, institution?: string): string {
		if (institution) return institution;
		switch (provider) {
			case 'simplefin':
				return 'SimpleFIN';
			case 'plaid':
				return 'Plaid';
			case 'stripe':
				return 'Stripe';
			default:
				return 'Manual';
		}
	}

	function startInlineRefresh(id: string, currentValue: number) {
		inlineItemId = id;
		inlineValueStr = currentValue.toFixed(2);
		inlineError = '';
	}

	function cancelInlineRefresh() {
		inlineItemId = null;
		inlineValueStr = '';
		inlineError = '';
	}

	async function saveInlineRefresh(id: string) {
		const parsed = Number(inlineValueStr);
		if (!Number.isFinite(parsed) || parsed < 0) {
			inlineError = 'Enter a non-negative amount.';
			return;
		}
		inlineSaving = true;
		inlineError = '';
		try {
			await updateManualBalanceItem(id, {
				currentValue: parsed,
				confirmValuation: true
			});
			inlineItemId = null;
			await onUpdated();
		} catch (err: any) {
			inlineError = err?.message || 'Failed to update value.';
		} finally {
			inlineSaving = false;
		}
	}

	let cashAndBankingTotal = $derived(balanceSheet.summary.cashTotal);
	let investmentsTotal = $derived(balanceSheet.summary.investmentTotal);
	let manualAssetsTotal = $derived(balanceSheet.summary.manualAssetsTotal);
	let totalDebtCount = $derived(
		balanceSheet.creditCards.length +
			balanceSheet.loans.length +
			balanceSheet.manualLiabilities.length
	);
</script>

<section aria-label="Balance sheet" data-testid="balance-sheet-section" class="space-y-4">
	<div class="flex flex-wrap items-center justify-between gap-3">
		<div class="space-y-0.5">
			<h2 class="text-base font-semibold text-ink-primary">Balance Sheet</h2>
			<div class="flex flex-wrap items-center gap-2 text-xs text-ink-secondary tabular-nums">
				<span class="inline-flex items-center gap-1 rounded-full bg-subtle px-2.5 py-0.5">
					Assets <strong class="text-status-good">{fmtMoney(balanceSheet.summary.totalAssets)}</strong>
				</span>
				<span class="inline-flex items-center gap-1 rounded-full bg-subtle px-2.5 py-0.5">
					Debt <strong class="text-status-danger">{fmtMoney(balanceSheet.summary.totalDebt)}</strong>
				</span>
				<span class="inline-flex items-center gap-1 rounded-full bg-subtle px-2.5 py-0.5">
					Net Worth
					<strong
						class={balanceSheet.summary.totalNetWorth < -0.005
							? 'text-status-danger'
							: 'text-ink-primary'}
					>
						{fmtMoney(balanceSheet.summary.totalNetWorth)}
					</strong>
				</span>
			</div>
		</div>

		{#if canEdit}
			<button
				type="button"
				data-testid="add-manual-item-btn"
				onclick={onAddManualItem}
				class="rounded-xl bg-accent-primary px-3.5 py-2 text-xs font-semibold text-accent-primary-text hover:opacity-90 transition-opacity"
			>
				+ Add Asset / Liability
			</button>
		{/if}
	</div>

	<div class="grid grid-cols-1 lg:grid-cols-2 gap-4 items-start">
		<!-- ASSETS COLUMN -->
		<div data-testid="balance-sheet-assets-col" class="space-y-4">
			<!-- Cash & Banking -->
			<div class="rounded-2xl border border-border bg-surface p-4 sm:p-5 shadow-xs space-y-3">
				<div class="flex items-center justify-between gap-2">
					<div>
						<h3 class="text-xs font-semibold uppercase tracking-wider text-ink-muted">
							Cash &amp; Banking
						</h3>
					</div>
					<span class="text-sm font-bold text-ink-primary tabular-nums">
						{fmtMoney(cashAndBankingTotal)}
					</span>
				</div>

				{#if balanceSheet.cashAccounts.length === 0}
					<p class="text-xs text-ink-muted">No checking, savings, or cash accounts yet.</p>
				{:else}
					<ul class="divide-y divide-border/70">
						{#each balanceSheet.cashAccounts as acct (acct.id)}
							<li class="py-2.5 first:pt-0 last:pb-0 flex items-center justify-between gap-3">
								<div class="min-w-0">
									<p class="text-xs font-semibold text-ink-primary truncate">{acct.name}</p>
									<p class="text-[11px] text-ink-muted">
										{acct.type} · {providerLabel(acct.syncProvider, acct.institutionName)}
									</p>
								</div>
								<span class="text-xs font-semibold text-ink-primary tabular-nums shrink-0">
									{fmtMoney(acct.currentBalance)}
								</span>
							</li>
						{/each}
					</ul>
				{/if}
			</div>

			<!-- Off-Budget Investments -->
			<div class="rounded-2xl border border-border bg-surface p-4 sm:p-5 shadow-xs space-y-3">
				<div class="flex items-center justify-between gap-2">
					<div class="flex items-center gap-2">
						<h3 class="text-xs font-semibold uppercase tracking-wider text-ink-muted">
							Investments
						</h3>
						<span class="text-[10px] font-medium text-ink-muted bg-subtle px-2 py-0.5 rounded-full">
							Off-Budget
						</span>
					</div>
					<span class="text-sm font-bold text-ink-primary tabular-nums">
						{fmtMoney(investmentsTotal)}
					</span>
				</div>

				{#if balanceSheet.investmentAccounts.length === 0}
					<p class="text-xs text-ink-muted">
						No off-budget retirement, brokerage, or HSA accounts yet.
					</p>
				{:else}
					<ul class="divide-y divide-border/70">
						{#each balanceSheet.investmentAccounts as acct (acct.id)}
							<li class="py-2.5 first:pt-0 last:pb-0 flex items-center justify-between gap-3">
								<div class="min-w-0">
									<p class="text-xs font-semibold text-ink-primary truncate">{acct.name}</p>
									<p class="text-[11px] text-ink-muted">
										{providerLabel(acct.syncProvider, acct.institutionName)}
									</p>
								</div>
								<span class="text-xs font-semibold text-ink-primary tabular-nums shrink-0">
									{fmtMoney(acct.currentBalance)}
								</span>
							</li>
						{/each}
					</ul>
				{/if}
			</div>

			<!-- Manual Property, Vehicles & Other Assets -->
			<div class="rounded-2xl border border-border bg-surface p-4 sm:p-5 shadow-xs space-y-3">
				<div class="flex items-center justify-between gap-2">
					<h3 class="text-xs font-semibold uppercase tracking-wider text-ink-muted">
						Property, Vehicles &amp; Other Assets
					</h3>
					<span class="text-sm font-bold text-ink-primary tabular-nums">
						{fmtMoney(manualAssetsTotal)}
					</span>
				</div>

				{#if balanceSheet.manualAssets.length === 0}
					<p class="text-xs text-ink-muted">
						No manual assets tracked yet. Add a home, vehicle, or other fixed-value asset.
					</p>
				{:else}
					<ul class="divide-y divide-border/70">
						{#each balanceSheet.manualAssets as asset (asset.id)}
							<li data-testid="manual-asset-row-{asset.id}" class="py-3 first:pt-0 last:pb-0 space-y-2">
								<div class="flex flex-wrap items-start justify-between gap-2">
									<div class="space-y-1 min-w-0">
										<div class="flex flex-wrap items-center gap-1.5">
											<span class="text-xs font-semibold text-ink-primary">{asset.name}</span>
											<span class="text-[10px] font-medium bg-subtle text-ink-secondary px-2 py-0.5 rounded-full">
												{categoryLabel(asset.category)}
											</span>
											{#if asset.isStale}
												<span
													data-testid="stale-badge-{asset.id}"
													class="inline-flex items-center gap-1 rounded-full bg-status-warn-bg text-status-warn px-2 py-0.5 text-[10px] font-semibold"
												>
													Updated {asset.daysSinceValued} days ago
												</span>
											{/if}
										</div>
									</div>

									<div class="flex items-center gap-2 shrink-0">
										{#if canEdit && inlineItemId !== asset.id}
											{#if asset.isStale}
												<button
													type="button"
													data-testid="inline-refresh-btn-{asset.id}"
													onclick={() => startInlineRefresh(asset.id, asset.currentValue)}
													class="text-[11px] font-semibold text-status-warn hover:underline"
												>
													Refresh value
												</button>
											{/if}
											<button
												type="button"
												data-testid="edit-manual-item-btn-{asset.id}"
												onclick={() => onEditManualItem({ kind: 'asset', item: asset })}
												class="text-[11px] font-medium text-accent-pop hover:underline"
											>
												Edit
											</button>
										{/if}
									</div>
								</div>

								{#if asset.linkedLoan}
									<div
										data-testid="paired-equity-grid-{asset.id}"
										class="grid grid-cols-3 gap-2 rounded-xl border border-border/80 bg-subtle/50 px-3 py-2 text-[11px] tabular-nums"
									>
										<div>
											<p class="text-ink-muted">Gross Value</p>
											<p class="font-semibold text-ink-primary">{fmtMoney(asset.currentValue)}</p>
										</div>
										<div>
											<p class="text-ink-muted truncate" title={asset.linkedLoan.accountName}>
												Loan ({asset.linkedLoan.accountName})
											</p>
											<p class="font-semibold text-status-danger">
												{fmtMoney(asset.linkedLoan.loanBalance)}
											</p>
										</div>
										<div>
											<p class="text-ink-muted">Net Equity</p>
											<p
												data-testid="manual-asset-equity-{asset.id}"
												class="font-bold {asset.netEquity < -0.005
													? 'text-status-danger'
													: 'text-status-good'}"
											>
												{fmtMoney(asset.netEquity)}
											</p>
										</div>
									</div>
								{:else}
									<div class="flex items-center justify-between text-xs tabular-nums">
										<span class="text-ink-muted text-[11px]">Unlinked asset</span>
										<span class="font-semibold text-ink-primary">{fmtMoney(asset.currentValue)}</span>
									</div>
								{/if}

								{#if inlineItemId === asset.id}
									<div
										data-testid="inline-refresh-form-{asset.id}"
										class="rounded-xl border border-border bg-canvas p-2.5 space-y-2"
									>
										<div class="flex flex-wrap items-center gap-2">
											<input
												type="number"
												step="0.01"
												min="0"
												data-testid="inline-refresh-input-{asset.id}"
												bind:value={inlineValueStr}
												aria-label="Updated dollar value for {asset.name}"
												class="flex-1 min-w-[120px] rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs text-ink-primary tabular-nums focus:outline-none focus:ring-2 focus:ring-accent-pop"
											/>
											<button
												type="button"
												data-testid="inline-refresh-save-{asset.id}"
												onclick={() => void saveInlineRefresh(asset.id)}
												disabled={inlineSaving}
												class="rounded-lg bg-accent-primary px-3 py-1.5 text-xs font-semibold text-accent-primary-text hover:opacity-90 disabled:opacity-50"
											>
												{inlineSaving ? 'Saving...' : 'Save'}
											</button>
											<button
												type="button"
												onclick={cancelInlineRefresh}
												disabled={inlineSaving}
												class="text-xs text-ink-muted hover:text-ink-primary"
											>
												Cancel
											</button>
										</div>
										{#if inlineError}
											<p class="text-[11px] text-status-danger">{inlineError}</p>
										{/if}
									</div>
								{/if}
							</li>
						{/each}
					</ul>
				{/if}
			</div>
		</div>

		<!-- UNIFIED DEBT COLUMN -->
		<div
			data-testid="balance-sheet-debt-col"
			class="rounded-2xl border border-border bg-surface p-4 sm:p-5 shadow-xs space-y-4"
		>
			<div class="flex items-center justify-between gap-2 border-b border-border pb-3">
				<div>
					<h3 class="text-xs font-semibold uppercase tracking-wider text-ink-muted">
						Debt
					</h3>
					<p class="text-[11px] text-ink-secondary mt-0.5">
						All credit cards, synced loans, and manual liabilities in one place.
					</p>
				</div>
				<span
					data-testid="balance-sheet-debt-total"
					class="text-sm font-bold tabular-nums {balanceSheet.summary.totalDebt <= 0.005
						? 'text-status-good'
						: 'text-status-danger'}"
				>
					{fmtMoney(balanceSheet.summary.totalDebt)}
				</span>
			</div>

			{#if totalDebtCount === 0}
				<p class="text-xs text-status-good font-medium py-2">
					No credit card balances, loans, or manual liabilities recorded.
				</p>
			{:else}
				<!-- Credit Cards -->
				{#if balanceSheet.creditCards.length > 0}
					<div class="space-y-2">
						<div class="flex items-center justify-between text-[11px] font-semibold text-ink-muted">
							<span>Credit Cards</span>
							<span class="tabular-nums">{fmtMoney(balanceSheet.summary.creditCardDebtTotal)}</span>
						</div>
						<ul class="divide-y divide-border/70">
							{#each balanceSheet.creditCards as card (card.id)}
								<li class="py-2 flex items-center justify-between gap-3">
									<div class="min-w-0 space-y-0.5">
										<div class="flex flex-wrap items-center gap-1.5">
											<p class="text-xs font-semibold text-ink-primary truncate">{card.name}</p>
											{#if card.debtPayoffCategoryName}
												<span class="text-[10px] font-medium rounded-full bg-surface-muted border border-border/70 text-ink-secondary px-2 py-0.5">
													Budget: {card.debtPayoffCategoryName}
												</span>
											{/if}
										</div>
										<p class="text-[11px] text-ink-muted">
											{providerLabel(card.syncProvider, card.institutionName)}{card.aprPercentage > 0
												? ` · ${card.aprPercentage.toFixed(2)}% APR`
												: ''}
										</p>
									</div>
									<span class="text-xs font-semibold text-ink-primary tabular-nums shrink-0">
										{fmtMoney(card.debtAmount)}
									</span>
								</li>
							{/each}
						</ul>
					</div>
				{/if}

				<!-- Loans (synced + manual loan accounts) -->
				{#if balanceSheet.loans.length > 0}
					<div class="space-y-2">
						<div class="flex items-center justify-between text-[11px] font-semibold text-ink-muted">
							<span>Loans</span>
							<span class="tabular-nums">{fmtMoney(balanceSheet.summary.loanDebtTotal)}</span>
						</div>
						<ul class="divide-y divide-border/70">
							{#each balanceSheet.loans as loan (loan.id)}
								<li data-testid="debt-loan-row-{loan.id}" class="py-2 flex items-center justify-between gap-3">
									<div class="min-w-0 space-y-0.5">
										<div class="flex flex-wrap items-center gap-1.5">
											<p class="text-xs font-semibold text-ink-primary truncate">{loan.name}</p>
											{#if loan.linkedAssetName}
												<span
													data-testid="loan-linked-badge-{loan.id}"
													class="text-[10px] font-semibold rounded-full bg-accent-tint text-accent-pop px-2 py-0.5"
												>
													Linked to {loan.linkedAssetName}
												</span>
											{/if}
											{#if loan.debtPayoffCategoryName}
												<span
													data-testid="loan-budget-badge-{loan.id}"
													class="text-[10px] font-medium rounded-full bg-surface-muted border border-border/70 text-ink-secondary px-2 py-0.5"
												>
													Budget: {loan.debtPayoffCategoryName}
												</span>
											{/if}
										</div>
										<p class="text-[11px] text-ink-muted">
											Off-Budget · {providerLabel(loan.syncProvider, loan.institutionName)}{loan.aprPercentage > 0
												? ` · ${loan.aprPercentage.toFixed(2)}% APR`
												: ''}
										</p>
									</div>
									<span class="text-xs font-semibold text-ink-primary tabular-nums shrink-0">
										{fmtMoney(loan.debtAmount)}
									</span>
								</li>
							{/each}
						</ul>
					</div>
				{/if}

				<!-- Manual Liabilities -->
				{#if balanceSheet.manualLiabilities.length > 0}
					<div class="space-y-2">
						<div class="flex items-center justify-between text-[11px] font-semibold text-ink-muted">
							<span>Manual Liabilities</span>
							<span class="tabular-nums">{fmtMoney(balanceSheet.summary.manualLiabilitiesTotal)}</span>
						</div>
						<ul class="divide-y divide-border/70">
							{#each balanceSheet.manualLiabilities as liab (liab.id)}
								<li data-testid="manual-liability-row-{liab.id}" class="py-2 space-y-2">
									<div class="flex items-center justify-between gap-3">
										<div class="min-w-0 flex flex-wrap items-center gap-1.5">
											<span class="text-xs font-semibold text-ink-primary truncate">{liab.name}</span>
											{#if liab.isStale}
												<span
													data-testid="stale-badge-{liab.id}"
													class="inline-flex items-center rounded-full bg-status-warn-bg text-status-warn px-2 py-0.5 text-[10px] font-semibold"
												>
													Updated {liab.daysSinceValued} days ago
												</span>
											{/if}
										</div>
										<div class="flex items-center gap-2 shrink-0">
											{#if canEdit && inlineItemId !== liab.id}
												{#if liab.isStale}
													<button
														type="button"
														data-testid="inline-refresh-btn-{liab.id}"
														onclick={() => startInlineRefresh(liab.id, liab.currentValue)}
														class="text-[11px] font-semibold text-status-warn hover:underline"
													>
														Refresh value
													</button>
												{/if}
												<button
													type="button"
													data-testid="edit-manual-item-btn-{liab.id}"
													onclick={() => onEditManualItem({ kind: 'liability', item: liab })}
													class="text-[11px] font-medium text-accent-pop hover:underline"
												>
													Edit
												</button>
											{/if}
											<span class="text-xs font-semibold text-ink-primary tabular-nums">
												{fmtMoney(liab.currentValue)}
											</span>
										</div>
									</div>

									{#if inlineItemId === liab.id}
										<div
											data-testid="inline-refresh-form-{liab.id}"
											class="rounded-xl border border-border bg-canvas p-2.5 space-y-2"
										>
											<div class="flex flex-wrap items-center gap-2">
												<input
													type="number"
													step="0.01"
													min="0"
													data-testid="inline-refresh-input-{liab.id}"
													bind:value={inlineValueStr}
													aria-label="Updated dollar amount for {liab.name}"
													class="flex-1 min-w-[120px] rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs text-ink-primary tabular-nums focus:outline-none focus:ring-2 focus:ring-accent-pop"
												/>
												<button
													type="button"
													data-testid="inline-refresh-save-{liab.id}"
													onclick={() => void saveInlineRefresh(liab.id)}
													disabled={inlineSaving}
													class="rounded-lg bg-accent-primary px-3 py-1.5 text-xs font-semibold text-accent-primary-text hover:opacity-90 disabled:opacity-50"
												>
													{inlineSaving ? 'Saving...' : 'Save'}
												</button>
												<button
													type="button"
													onclick={cancelInlineRefresh}
													disabled={inlineSaving}
													class="text-xs text-ink-muted hover:text-ink-primary"
												>
													Cancel
												</button>
											</div>
											{#if inlineError}
												<p class="text-[11px] text-status-danger">{inlineError}</p>
											{/if}
										</div>
									{/if}
								</li>
							{/each}
						</ul>
					</div>
				{/if}
			{/if}
		</div>
	</div>
</section>

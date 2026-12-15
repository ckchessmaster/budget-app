<script lang="ts">
	import type { InsightsPulse } from '$lib/types/insights';

	interface Props {
		pulse: InsightsPulse;
		canEdit?: boolean;
		onOpenConfigureEssentials: () => void;
	}

	let { pulse, canEdit = true, onOpenConfigureEssentials }: Props = $props();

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

	function fmtSignedPct(n: number): string {
		const abs = Math.abs(n).toFixed(1);
		if (n > 0.05) return `+${abs}%`;
		if (n < -0.05) return `-${abs}%`;
		return `${abs}%`;
	}

	let presetLabel = $derived(
		pulse.timeframe.preset === 'CUSTOM' ? 'Custom' : pulse.timeframe.preset
	);
</script>

<section aria-label="Headline financial metrics" data-testid="kpi-pulse-grid">
	<div class="grid grid-cols-2 lg:grid-cols-3 xl:grid-cols-5 gap-3 sm:gap-4">
		<!-- 1. Total Net Worth -->
		<article
			data-testid="kpi-card-net-worth"
			class="col-span-2 sm:col-span-1 rounded-2xl border border-border bg-surface p-4 sm:p-5 shadow-xs flex flex-col justify-between gap-3"
		>
			<div class="space-y-1">
				<div class="flex items-center justify-between gap-2">
					<span class="text-xs font-semibold text-ink-secondary">Total Net Worth</span>
					<span class="text-[11px] font-medium text-ink-muted bg-subtle px-2 py-0.5 rounded-full">
						Current
					</span>
				</div>
				<p
					data-testid="kpi-net-worth-value"
					class="text-2xl font-bold tracking-tight tabular-nums {pulse.netWorth.totalNetWorth < -0.005
						? 'text-status-danger'
						: 'text-ink-primary'}"
				>
					{fmtMoney(pulse.netWorth.totalNetWorth)}
				</p>
			</div>

			<div class="space-y-1.5">
				{#if pulse.netWorth.momAvailable && pulse.netWorth.momChangeAmount !== null}
					{@const delta = pulse.netWorth.momChangeAmount}
					{@const isPos = delta >= 0}
					<div class="flex flex-wrap items-center gap-1.5">
						<span
							data-testid="kpi-net-worth-mom"
							class="inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[11px] font-semibold tabular-nums {isPos
								? 'bg-status-good-bg text-status-good'
								: 'bg-status-danger-bg text-status-danger'}"
						>
							{fmtSignedMoney(delta)}
							{#if pulse.netWorth.momChangePct !== null}
								<span>({fmtSignedPct(pulse.netWorth.momChangePct)})</span>
							{/if}
						</span>
						<span class="text-[11px] text-ink-muted">vs last mo</span>
					</div>
				{:else}
					<span
						data-testid="kpi-net-worth-mom-empty"
						class="inline-flex items-center px-2 py-0.5 rounded-full text-[11px] font-medium bg-subtle text-ink-muted"
					>
						Not enough history yet
					</span>
				{/if}
				<p class="text-[11px] text-ink-muted tabular-nums">
					Assets {fmtMoney(pulse.netWorth.totalAssets)} − Debt {fmtMoney(pulse.netWorth.totalDebt)}
				</p>
			</div>
		</article>

		<!-- 2. Liquid Cash & Investments -->
		<article
			data-testid="kpi-card-liquid-assets"
			class="rounded-2xl border border-border bg-surface p-4 sm:p-5 shadow-xs flex flex-col justify-between gap-3"
		>
			<div class="space-y-1">
				<div class="flex items-center justify-between gap-2">
					<span class="text-xs font-semibold text-ink-secondary">Liquid Cash &amp; Investments</span>
					<span class="text-[11px] font-medium text-ink-muted bg-subtle px-2 py-0.5 rounded-full">
						Current
					</span>
				</div>
				<p
					data-testid="kpi-liquid-assets-value"
					class="text-2xl font-bold tracking-tight tabular-nums text-ink-primary"
				>
					{fmtMoney(pulse.liquidAssets.total)}
				</p>
			</div>

			<div class="space-y-1 text-[11px] text-ink-muted tabular-nums">
				<p>Cash {fmtMoney(pulse.liquidAssets.liquidCash)} · Invested {fmtMoney(pulse.liquidAssets.investments)}</p>
				<p>{pulse.liquidAssets.accountCount} accessible {pulse.liquidAssets.accountCount === 1 ? 'account' : 'accounts'}</p>
			</div>
		</article>

		<!-- 3. Total Debt -->
		<article
			data-testid="kpi-card-total-debt"
			class="rounded-2xl border border-border bg-surface p-4 sm:p-5 shadow-xs flex flex-col justify-between gap-3"
		>
			<div class="space-y-1">
				<div class="flex items-center justify-between gap-2">
					<span class="text-xs font-semibold text-ink-secondary">Total Debt</span>
					<span class="text-[11px] font-medium text-ink-muted bg-subtle px-2 py-0.5 rounded-full">
						Current
					</span>
				</div>
				<p
					data-testid="kpi-total-debt-value"
					class="text-2xl font-bold tracking-tight tabular-nums {pulse.totalDebt.total <= 0.005
						? 'text-status-good'
						: 'text-ink-primary'}"
				>
					{fmtMoney(pulse.totalDebt.total)}
				</p>
			</div>

			<div class="space-y-1 text-[11px] text-ink-muted tabular-nums">
				{#if pulse.totalDebt.total <= 0.005}
					<p class="text-status-good font-medium">Debt-free across cards &amp; loans</p>
				{:else}
					<p>
						Cards {fmtMoney(pulse.totalDebt.creditCardDebt)} · Loans {fmtMoney(pulse.totalDebt.loanDebt)}{#if pulse.totalDebt.manualLiabilitiesDebt > 0.005} · Manual {fmtMoney(pulse.totalDebt.manualLiabilitiesDebt)}{/if}
					</p>
					<p>{pulse.totalDebt.debtAccountCount} active debt {pulse.totalDebt.debtAccountCount === 1 ? 'balance' : 'balances'}</p>
				{/if}
			</div>
		</article>

		<!-- 4. True Savings Rate -->
		<article
			data-testid="kpi-card-savings-rate"
			class="rounded-2xl border border-border bg-surface p-4 sm:p-5 shadow-xs flex flex-col justify-between gap-3"
		>
			<div class="space-y-1">
				<div class="flex items-center justify-between gap-2">
					<span class="text-xs font-semibold text-ink-secondary">True Savings Rate</span>
					<span
						data-testid="kpi-savings-rate-timeframe"
						class="text-[11px] font-semibold text-accent-pop bg-accent-tint px-2 py-0.5 rounded-full"
					>
						{presetLabel}
					</span>
				</div>
				{#if pulse.savingsRate.available && pulse.savingsRate.ratePct !== null}
					{@const rate = pulse.savingsRate.ratePct}
					<p
						data-testid="kpi-savings-rate-value"
						class="text-2xl font-bold tracking-tight tabular-nums {rate >= 20
							? 'text-status-good'
							: rate < 0
								? 'text-status-danger'
								: 'text-ink-primary'}"
					>
						{rate.toFixed(1)}%
					</p>
				{:else}
					<p
						data-testid="kpi-savings-rate-empty"
						class="text-2xl font-bold tracking-tight text-ink-muted"
					>
						—
					</p>
				{/if}
			</div>

			<div class="space-y-1 text-[11px] text-ink-muted tabular-nums">
				{#if pulse.savingsRate.available}
					<p>{fmtMoney(pulse.savingsRate.totalSaved)} saved of {fmtMoney(pulse.savingsRate.totalNetIncome)} net income</p>
					<p>
						Sinking {fmtMoney(pulse.savingsRate.netSinkingFundAdditions)} · Invest {fmtMoney(pulse.savingsRate.investmentContributions)} · Debt {fmtMoney(pulse.savingsRate.debtPrincipalPaid)}
					</p>
				{:else}
					<p>No on-budget net income recorded in this timeframe.</p>
				{/if}
			</div>
		</article>

		<!-- 5. Emergency Runway -->
		<article
			data-testid="kpi-card-emergency-runway"
			class="col-span-2 lg:col-span-2 xl:col-span-1 rounded-2xl border border-border bg-surface p-4 sm:p-5 shadow-xs flex flex-col justify-between gap-3"
		>
			<div class="space-y-1">
				<div class="flex items-center justify-between gap-2">
					<span class="text-xs font-semibold text-ink-secondary">Emergency Runway</span>
					{#if canEdit}
						<button
							type="button"
							data-testid="configure-essentials-btn"
							onclick={onOpenConfigureEssentials}
							class="text-[11px] font-semibold text-accent-pop hover:underline"
						>
							Configure
						</button>
					{/if}
				</div>

				{#if pulse.emergencyRunway.status === 'READY' && pulse.emergencyRunway.runwayMonths !== null}
					{@const months = pulse.emergencyRunway.runwayMonths}
					<p
						data-testid="kpi-emergency-runway-value"
						class="text-2xl font-bold tracking-tight tabular-nums {months >= 3
							? 'text-status-good'
							: months >= 1
								? 'text-status-warn'
								: 'text-status-danger'}"
					>
						{months.toFixed(1)} Months
					</p>
				{:else}
					<p
						data-testid="kpi-emergency-runway-unconfigured"
						class="text-lg font-bold tracking-tight text-ink-muted"
					>
						{pulse.emergencyRunway.status === 'NEEDS_ESSENTIALS' ? 'Needs Essentials' : 'No Monthly Burn'}
					</p>
				{/if}
			</div>

			<div class="space-y-1.5 text-[11px] text-ink-muted tabular-nums">
				{#if pulse.emergencyRunway.status === 'READY'}
					<p>
						{fmtMoney(pulse.emergencyRunway.totalRunwayCash)} runway cash ÷ {fmtMoney(pulse.emergencyRunway.bareBonesMonthlyBurn)}/mo burn
					</p>
					<p>
						Emergency Fund {fmtMoney(pulse.emergencyRunway.emergencyFundBalance)} · Unallocated {fmtMoney(pulse.emergencyRunway.unallocatedLiquidCash)}
					</p>
				{:else if pulse.emergencyRunway.status === 'NEEDS_ESSENTIALS'}
					<p>Tag essential categories to calculate runway.</p>
					{#if canEdit}
						<button
							type="button"
							data-testid="runway-configure-cta-btn"
							onclick={onOpenConfigureEssentials}
							class="inline-flex items-center px-2.5 py-1 rounded-lg bg-accent-tint text-accent-pop font-semibold hover:opacity-90 transition-opacity"
						>
							Configure Essentials
						</button>
					{/if}
				{:else}
					<p>Add monthly budgets to essential categories to calculate runway.</p>
					<a
						href="/budget"
						data-testid="runway-budget-link"
						class="inline-flex items-center font-semibold text-accent-pop hover:underline"
					>
						Set budgets in Budget →
					</a>
				{/if}
			</div>
		</article>
	</div>
</section>

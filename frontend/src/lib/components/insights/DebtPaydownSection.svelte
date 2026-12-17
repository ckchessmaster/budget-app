<script lang="ts">
	import type { DebtPaydownMonthPoint, DebtPaydownResponse, LinkedDebtPaydownItem } from '$lib/types/insights';

	interface Props {
		debtPaydown: DebtPaydownResponse;
		presetLabel: string;
	}

	let { debtPaydown, presetLabel }: Props = $props();

	let selectedAccountId = $state<string>('all');
	let hoveredIdx = $state<number | null>(null);

	function fmtMoney(v: number): string {
		const abs = Math.abs(v).toLocaleString('en-US', {
			minimumFractionDigits: 0,
			maximumFractionDigits: 0
		});
		return v < -0.5 ? `-$${abs}` : `$${abs}`;
	}

	function fmtPayoffDate(ym: string | null): string {
		if (!ym) return '—';
		const [yStr, mStr] = ym.split('-');
		const y = Number(yStr);
		const m = Number(mStr);
		if (!Number.isFinite(y) || !Number.isFinite(m) || m < 1 || m > 12) return ym;
		const d = new Date(Date.UTC(y, m - 1, 1));
		return d.toLocaleDateString('en-US', { month: 'short', year: 'numeric', timeZone: 'UTC' });
	}

	let visibleItems = $derived.by(() => {
		if (selectedAccountId === 'all') return debtPaydown.items;
		const match = debtPaydown.items.find((it) => it.accountId === selectedAccountId);
		return match ? [match] : debtPaydown.items;
	});

	// Combined or single-item monthly series for the SVG chart
	let chartSeries = $derived.by<DebtPaydownMonthPoint[]>(() => {
		const items = visibleItems;
		if (items.length === 0) return [];
		if (items.length === 1) return items[0].series;

		const base = items[0].series;
		return base.map((pt, idx) => {
			let balanceOwed = 0;
			let plannedPayment = 0;
			let actualPayment = 0;
			let hasSnapshot = false;
			const seenCats = new Set<string>();
			for (const it of items) {
				const p = it.series[idx];
				if (!p) continue;
				balanceOwed += p.balanceOwed;
				if (p.hasSnapshot) hasSnapshot = true;
				if (!seenCats.has(it.categoryId)) {
					seenCats.add(it.categoryId);
					plannedPayment += p.plannedPayment;
					actualPayment += p.actualPayment;
				}
			}
			return {
				month: pt.month,
				label: pt.label,
				balanceOwed: Math.round(balanceOwed * 100) / 100,
				plannedPayment: Math.round(plannedPayment * 100) / 100,
				actualPayment: Math.round(actualPayment * 100) / 100,
				hasSnapshot,
				isLive: pt.isLive
			};
		});
	});

	const W = 720;
	const H = 220;
	const PAD_L = 64;
	const PAD_R = 20;
	const PAD_T = 18;
	const PAD_B = 34;

	let bounds = $derived.by(() => {
		const pts = chartSeries;
		if (pts.length === 0) {
			return { minY: 0, maxY: 1000 };
		}
		let minV = Infinity;
		let maxV = -Infinity;
		for (const p of pts) {
			if (p.balanceOwed < minV) minV = p.balanceOwed;
			if (p.balanceOwed > maxV) maxV = p.balanceOwed;
		}
		minV = Math.max(0, minV * 0.9);
		if (maxV <= minV) {
			maxV = minV + 1000;
		} else {
			maxV = maxV * 1.08;
		}
		return { minY: minV, maxY: maxV };
	});

	function xFor(idx: number, count: number): number {
		if (count <= 1) return PAD_L + (W - PAD_L - PAD_R) / 2;
		return PAD_L + (idx / (count - 1)) * (W - PAD_L - PAD_R);
	}

	function yFor(val: number): number {
		const span = bounds.maxY - bounds.minY || 1;
		return PAD_T + ((bounds.maxY - val) / span) * (H - PAD_T - PAD_B);
	}

	let coords = $derived(
		chartSeries.map((p, idx) => ({
			...p,
			idx,
			x: xFor(idx, chartSeries.length),
			y: yFor(p.balanceOwed)
		}))
	);

	let solidLinePath = $derived.by(() => {
		if (coords.length === 0) return '';
		const last = coords[coords.length - 1];
		const endIdx = last?.isLive && coords.length >= 2 ? coords.length - 1 : coords.length;
		if (endIdx <= 0) return '';
		return coords
			.slice(0, endIdx)
			.map((c, i) => `${i === 0 ? 'M' : 'L'}${c.x.toFixed(1)},${c.y.toFixed(1)}`)
			.join(' ');
	});

	let liveTailPath = $derived.by(() => {
		if (coords.length < 2) return '';
		const prev = coords[coords.length - 2];
		const last = coords[coords.length - 1];
		if (!last.isLive) return '';
		return `M${prev.x.toFixed(1)},${prev.y.toFixed(1)} L${last.x.toFixed(1)},${last.y.toFixed(1)}`;
	});

	let yTicks = $derived.by(() => {
		const mid = (bounds.minY + bounds.maxY) / 2;
		return [bounds.maxY, mid, bounds.minY].map((val) => ({
			val,
			y: yFor(val),
			label: fmtMoney(val)
		}));
	});

	let hoveredPoint = $derived(
		hoveredIdx !== null && hoveredIdx >= 0 && hoveredIdx < coords.length ? coords[hoveredIdx] : null
	);

	function payoffBadge(item: LinkedDebtPaydownItem): { text: string; tone: string } {
		switch (item.payoffStatus) {
			case 'PAID_OFF':
				return { text: 'Paid Off', tone: 'bg-status-good-bg text-status-good border-status-good/30' };
			case 'ON_TRACK':
				return {
					text: `Est. ${fmtPayoffDate(item.estimatedPayoffDate)} (${item.estimatedPayoffMonths} mo)`,
					tone: 'bg-accent-tint text-accent-pop border-accent-pop/25'
				};
			case 'PAYMENT_BELOW_INTEREST':
				return {
					text: 'Payment below monthly interest',
					tone: 'bg-status-danger-bg text-status-danger border-status-danger/30'
				};
			default:
				return {
					text: 'Add payments to project payoff',
					tone: 'bg-surface-muted text-ink-secondary border-border'
				};
		}
	}
</script>

<section
	id="debt-paydown"
	data-testid="debt-paydown-section"
	class="rounded-2xl border border-border bg-surface p-5 sm:p-6 shadow-sm space-y-5"
>
	<div class="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
		<div>
			<p class="text-[11px] font-semibold uppercase tracking-wider text-ink-muted">
				Debt Paydown Over Time · {presetLabel}
			</p>
			<h2 class="text-lg font-semibold text-ink-primary mt-0.5">
				Linked Loans &amp; Credit Cards
			</h2>
			<p class="text-xs text-ink-secondary mt-0.5">
				Monthly balance trajectory alongside budgeted vs. actual payments in each linked category.
			</p>
		</div>

		{#if debtPaydown.items.length > 0}
			<div class="flex flex-wrap items-center gap-4 text-right">
				<div>
					<p class="text-[11px] text-ink-muted">Current Debt</p>
					<p class="text-sm font-mono font-semibold text-ink-primary">
						{fmtMoney(debtPaydown.totalCurrentDebt)}
					</p>
				</div>
				<div>
					<p class="text-[11px] text-ink-muted">Paid ({presetLabel})</p>
					<p class="text-sm font-mono font-semibold text-status-good">
						{fmtMoney(debtPaydown.totalPeriodPaid)}
					</p>
				</div>
				<div>
					<p class="text-[11px] text-ink-muted">Planned ({presetLabel})</p>
					<p class="text-sm font-mono font-semibold text-ink-secondary">
						{fmtMoney(debtPaydown.totalPeriodPlanned)}
					</p>
				</div>
			</div>
		{/if}
	</div>

	{#if debtPaydown.items.length === 0}
		<div class="rounded-xl border border-dashed border-border bg-canvas/50 p-6 text-center space-y-2">
			<p class="text-sm font-medium text-ink-primary">No debt accounts linked to budget categories yet</p>
			<p class="text-xs text-ink-secondary max-w-md mx-auto">
				Link a loan (Mortgage, Auto, Student Loan) or Debt Paydown credit card to a budget category on the Accounts page to track balance paydown and payoff dates here.
			</p>
			<div class="pt-1">
				<a
					href="/accounts"
					class="inline-flex items-center rounded-lg border border-border bg-surface px-3 py-1.5 text-xs font-medium text-ink-primary hover:bg-surface-muted transition-colors"
				>
					Link Debt on Accounts
				</a>
			</div>
		</div>
	{:else}
		{#if debtPaydown.items.length > 1}
			<div class="flex flex-wrap items-center gap-1.5">
				<button
					type="button"
					onclick={() => (selectedAccountId = 'all')}
					class="rounded-full px-3 py-1 text-xs font-medium transition-colors {selectedAccountId === 'all'
						? 'bg-accent-pop text-canvas'
						: 'bg-surface-muted text-ink-secondary hover:text-ink-primary'}"
				>
					All Linked Debts ({debtPaydown.items.length})
				</button>
				{#each debtPaydown.items as item (item.accountId)}
					<button
						type="button"
						onclick={() => (selectedAccountId = item.accountId)}
						class="rounded-full px-3 py-1 text-xs font-medium transition-colors {selectedAccountId === item.accountId
							? 'bg-accent-pop text-canvas'
							: 'bg-surface-muted text-ink-secondary hover:text-ink-primary'}"
					>
						{item.accountName}
					</button>
				{/each}
			</div>
		{/if}

		<!-- Balance Trajectory SVG Chart -->
		{#if chartSeries.length > 0}
			<div class="relative rounded-xl border border-border/80 bg-canvas/40 p-3">
				<svg
					viewBox="0 0 {W} {H}"
					class="w-full h-48 sm:h-56 overflow-visible select-none"
					role="img"
					aria-label="Linked debt balance trajectory"
				>
					{#each yTicks as tick}
						<line
							x1={PAD_L}
							y1={tick.y}
							x2={W - PAD_R}
							y2={tick.y}
							stroke="currentColor"
							class="text-border/60"
							stroke-dasharray="3 3"
						/>
						<text
							x={PAD_L - 8}
							y={tick.y + 4}
							text-anchor="end"
							class="fill-ink-muted text-[10px] font-mono"
						>
							{tick.label}
						</text>
					{/each}

					{#if solidLinePath}
						<path
							d={solidLinePath}
							fill="none"
							stroke="currentColor"
							stroke-width="2.5"
							stroke-linecap="round"
							stroke-linejoin="round"
							class="text-accent-pop"
						/>
					{/if}
					{#if liveTailPath}
						<path
							d={liveTailPath}
							fill="none"
							stroke="currentColor"
							stroke-width="2.5"
							stroke-dasharray="5 4"
							stroke-linecap="round"
							class="text-accent-pop"
						/>
					{/if}

					{#each coords as pt (pt.month)}
						<circle
							cx={pt.x}
							cy={pt.y}
							r={hoveredIdx === pt.idx ? 5.5 : 3.5}
							class="fill-accent-pop stroke-surface"
							stroke-width="2"
						/>
						<circle
							cx={pt.x}
							cy={pt.y}
							r="14"
							fill="transparent"
							role="button"
							tabindex="0"
							aria-label="{pt.label}: balance {fmtMoney(pt.balanceOwed)}, paid {fmtMoney(pt.actualPayment)}"
							onmouseenter={() => (hoveredIdx = pt.idx)}
							onmouseleave={() => (hoveredIdx = null)}
							onfocus={() => (hoveredIdx = pt.idx)}
							onblur={() => (hoveredIdx = null)}
							class="cursor-pointer outline-none"
						/>
						{#if coords.length <= 8 || pt.idx === 0 || pt.idx === coords.length - 1 || pt.idx % 2 === 0}
							<text
								x={pt.x}
								y={H - 10}
								text-anchor="middle"
								class="fill-ink-muted text-[10px]"
							>
								{pt.label}
							</text>
						{/if}
					{/each}
				</svg>

				{#if hoveredPoint}
					<div class="mt-2 flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-surface px-3 py-2 text-xs">
						<span class="font-semibold text-ink-primary">
							{hoveredPoint.label}{hoveredPoint.isLive ? ' (Live)' : ''}
						</span>
						<div class="flex flex-wrap items-center gap-4 font-mono">
							<span class="text-ink-primary">Owed: <strong>{fmtMoney(hoveredPoint.balanceOwed)}</strong></span>
							<span class="text-ink-secondary">Planned: {fmtMoney(hoveredPoint.plannedPayment)}</span>
							<span class="text-status-good">Paid: {fmtMoney(hoveredPoint.actualPayment)}</span>
						</div>
					</div>
				{/if}
			</div>
		{/if}

		<!-- Per-Debt Cards -->
		<div class="grid grid-cols-1 lg:grid-cols-2 gap-4">
			{#each visibleItems as item (item.accountId)}
				{@const badge = payoffBadge(item)}
				{@const maxBar = Math.max(
					1,
					...item.series.map((s) => Math.max(s.plannedPayment, s.actualPayment))
				)}
				<div
					data-testid="debt-paydown-card-{item.accountId}"
					class="rounded-xl border border-border bg-canvas/50 p-4 space-y-3"
				>
					<div class="flex flex-wrap items-start justify-between gap-2">
						<div class="min-w-0">
							<div class="flex items-center gap-2">
								<h3 class="text-sm font-semibold text-ink-primary truncate">{item.accountName}</h3>
								<span class="text-[10px] font-medium uppercase tracking-wide rounded bg-surface-muted px-1.5 py-0.5 text-ink-muted">
									{item.accountType === 'loan' ? 'Loan' : 'Card'}
								</span>
							</div>
							<p class="text-[11px] text-ink-secondary mt-0.5">
								Category: <span class="font-medium text-ink-primary">{item.categoryName}</span>
								{#if item.aprPercentage > 0}
									· {item.aprPercentage.toFixed(2)}% APR
								{/if}
							</p>
						</div>

						<span class="text-[11px] font-medium rounded-full border px-2.5 py-0.5 {badge.tone}">
							{badge.text}
						</span>
					</div>

					<div class="grid grid-cols-3 gap-2 text-xs">
						<div class="rounded-lg bg-surface p-2.5 border border-border/70">
							<p class="text-[10px] text-ink-muted">Current Owed</p>
							<p class="font-mono font-semibold text-ink-primary mt-0.5">{fmtMoney(item.currentDebt)}</p>
						</div>
						<div class="rounded-lg bg-surface p-2.5 border border-border/70">
							<p class="text-[10px] text-ink-muted">Period Change</p>
							<p
								class="font-mono font-semibold mt-0.5 {item.periodBalanceChange <= 0
									? 'text-status-good'
									: 'text-status-danger'}"
							>
								{item.periodBalanceChange <= 0 ? '' : '+'}{fmtMoney(item.periodBalanceChange)}
							</p>
						</div>
						<div class="rounded-lg bg-surface p-2.5 border border-border/70">
							<p class="text-[10px] text-ink-muted">Avg Payment</p>
							<p class="font-mono font-semibold text-ink-primary mt-0.5">
								{fmtMoney(item.averageMonthlyPayment)}/mo
							</p>
						</div>
					</div>

					{#if item.paidOffPct !== null && item.initialBaseline > 0}
						<div class="space-y-1">
							<div class="flex items-center justify-between text-[11px]">
								<span class="text-ink-secondary">
									Paid off {fmtMoney(item.paidOffAmount)} of {fmtMoney(item.initialBaseline)} baseline
								</span>
								<span class="font-mono font-semibold text-status-good">
									{item.paidOffPct.toFixed(1)}%
								</span>
							</div>
							<div class="h-2 w-full rounded-full bg-surface-muted overflow-hidden">
								<div
									class="h-full rounded-full bg-status-good transition-all"
									style="width: {Math.min(100, Math.max(0, item.paidOffPct))}%"
								></div>
							</div>
						</div>
					{/if}

					<!-- Planned vs. Paid Monthly Bars -->
					{#if item.series.length > 0}
						<div class="pt-1 space-y-1.5">
							<div class="flex items-center justify-between text-[11px] text-ink-muted">
								<span>Monthly Budgeted vs. Paid</span>
								<div class="flex items-center gap-3">
									<span class="inline-flex items-center gap-1">
										<span class="w-2 h-2 rounded-sm bg-ink-muted/35"></span> Planned
									</span>
									<span class="inline-flex items-center gap-1">
										<span class="w-2 h-2 rounded-sm bg-status-good"></span> Paid
									</span>
								</div>
							</div>
							<div class="grid gap-1.5" style="grid-template-columns: repeat({item.series.length}, minmax(0, 1fr))">
								{#each item.series as m (m.month)}
									<div class="flex flex-col items-center gap-1" title="{m.label}: Planned {fmtMoney(m.plannedPayment)}, Paid {fmtMoney(m.actualPayment)}">
										<div class="w-full h-12 flex items-end justify-center gap-0.5 bg-surface/60 rounded px-0.5 pt-1">
											<div
												class="w-1.5 rounded-t bg-ink-muted/35"
												style="height: {Math.round((m.plannedPayment / maxBar) * 100)}%"
											></div>
											<div
												class="w-1.5 rounded-t bg-status-good"
												style="height: {Math.round((m.actualPayment / maxBar) * 100)}%"
											></div>
										</div>
										<span class="text-[9px] text-ink-muted truncate w-full text-center">
											{m.label.split(' ')[0]}
										</span>
									</div>
								{/each}
							</div>
						</div>
					{/if}
				</div>
			{/each}
		</div>
	{/if}
</section>

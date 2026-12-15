<script lang="ts">
	import type { NetWorthTrajectoryPoint } from '$lib/types/insights';

	interface Props {
		points: NetWorthTrajectoryPoint[];
		presetLabel?: string;
	}

	let { points, presetLabel = 'YTD' }: Props = $props();

	let activeIndex = $state<number | null>(null);

	$effect(() => {
		if (points.length > 0) {
			activeIndex = points.length - 1;
		} else {
			activeIndex = null;
		}
	});

	const W = 760;
	const H = 250;
	const PAD_L = 62;
	const PAD_R = 24;
	const PAD_T = 18;
	const PAD_B = 34;
	const PLOT_W = W - PAD_L - PAD_R;
	const PLOT_H = H - PAD_T - PAD_B;

	function fmtMoney(n: number): string {
		const abs = Math.abs(n).toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		});
		return n < -0.005 ? `-$${abs}` : `$${abs}`;
	}

	function fmtCompactAxis(n: number): string {
		const sign = n < -0.005 ? '-' : '';
		const abs = Math.abs(n);
		if (abs >= 1_000_000) return `${sign}$${(abs / 1_000_000).toFixed(1)}M`;
		if (abs >= 1_000) return `${sign}$${Math.round(abs / 1_000)}k`;
		return `${sign}$${Math.round(abs)}`;
	}

	let chartData = $derived.by(() => {
		if (points.length === 0) {
			return null;
		}

		const allValues: number[] = [0];
		for (const p of points) {
			allValues.push(p.totalAssets, p.totalDebt, p.netWorth);
		}
		let minVal = Math.min(...allValues);
		let maxVal = Math.max(...allValues);
		if (Math.abs(maxVal - minVal) < 1) {
			maxVal = minVal + 100;
		}
		const pad = (maxVal - minVal) * 0.1;
		minVal = minVal < 0 ? minVal - pad : Math.max(0, minVal - pad * 0.5);
		maxVal = maxVal + pad;
		const span = maxVal - minVal || 1;

		const xFor = (idx: number) => {
			if (points.length === 1) return PAD_L + PLOT_W / 2;
			return PAD_L + (idx / (points.length - 1)) * PLOT_W;
		};
		const yFor = (val: number) => PAD_T + ((maxVal - val) / span) * PLOT_H;

		const coords = points.map((p, idx) => ({
			x: xFor(idx),
			yAssets: yFor(p.totalAssets),
			yDebt: yFor(p.totalDebt),
			yNetWorth: yFor(p.netWorth),
			point: p
		}));

		const buildPath = (subset: typeof coords, getY: (c: (typeof coords)[number]) => number) =>
			subset.map((c, idx) => `${idx === 0 ? 'M' : 'L'} ${c.x.toFixed(1)} ${getY(c).toFixed(1)}`).join(' ');

		const hasLiveTail = coords.length >= 2 && coords[coords.length - 1].point.isLive;
		const histCoords = hasLiveTail ? coords.slice(0, -1) : coords;

		const assetsHistPath =
			histCoords.length >= 2
				? buildPath(histCoords, (c) => c.yAssets)
				: '';
		const debtHistPath =
			histCoords.length >= 2
				? buildPath(histCoords, (c) => c.yDebt)
				: '';
		const nwHistPath =
			histCoords.length >= 2
				? buildPath(histCoords, (c) => c.yNetWorth)
				: '';

		const lastTwo = hasLiveTail ? coords.slice(-2) : [];
		const liveSeg = (getY: (c: (typeof coords)[number]) => number) =>
			lastTwo.length === 2 ? buildPath(lastTwo, getY) : '';

		const nwAreaPath =
			coords.length >= 2
				? `${buildPath(coords, (c) => c.yNetWorth)} L ${coords[coords.length - 1].x.toFixed(1)} ${yFor(Math.max(minVal, 0)).toFixed(1)} L ${coords[0].x.toFixed(1)} ${yFor(Math.max(minVal, 0)).toFixed(1)} Z`
				: '';

		const ticks = [0, 0.25, 0.5, 0.75, 1].map((t) => {
			const val = minVal + (1 - t) * span;
			return { val, y: PAD_T + t * PLOT_H, label: fmtCompactAxis(val) };
		});

		const zeroY = minVal < 0 && maxVal > 0 ? yFor(0) : null;

		return {
			coords,
			assetsHistPath,
			debtHistPath,
			nwHistPath,
			assetsLivePath: liveSeg((c) => c.yAssets),
			debtLivePath: liveSeg((c) => c.yDebt),
			nwLivePath: liveSeg((c) => c.yNetWorth),
			nwAreaPath,
			ticks,
			zeroY
		};
	});

	let selectedPoint = $derived(
		activeIndex !== null && points[activeIndex]
			? points[activeIndex]
			: points.length > 0
				? points[points.length - 1]
				: null
	);
</script>

<section
	aria-label="Net worth trajectory chart"
	data-testid="net-worth-trajectory-chart"
	class="rounded-2xl border border-border bg-surface p-4 sm:p-5 shadow-xs space-y-4"
>
	<div class="flex flex-wrap items-start justify-between gap-3">
		<div>
			<div class="flex items-center gap-2">
				<h2 class="text-sm font-semibold text-ink-primary">Net Worth Trajectory</h2>
				<span class="text-[11px] font-semibold text-accent-pop bg-accent-tint px-2 py-0.5 rounded-full">
					{presetLabel}
				</span>
			</div>
			<p class="text-xs text-ink-secondary mt-0.5">
				Monthly snapshots of Total Assets, Total Debt, and Net Worth plus live current balances.
			</p>
		</div>

		<div class="flex flex-wrap items-center gap-3 text-[11px] font-medium text-ink-secondary">
			<span class="inline-flex items-center gap-1.5">
				<span class="w-2.5 h-2.5 rounded-full" style="background-color: var(--accent-pop);"></span>
				Net Worth
			</span>
			<span class="inline-flex items-center gap-1.5">
				<span class="w-2.5 h-2.5 rounded-full" style="background-color: var(--status-good);"></span>
				Total Assets
			</span>
			<span class="inline-flex items-center gap-1.5">
				<span class="w-2.5 h-2.5 rounded-full" style="background-color: var(--status-danger);"></span>
				Total Debt
			</span>
		</div>
	</div>

	{#if selectedPoint}
		<div
			data-testid="trajectory-readout-bar"
			class="rounded-xl border border-border bg-subtle/70 px-3.5 py-2.5 flex flex-wrap items-center justify-between gap-3 text-xs"
		>
			<div class="flex items-center gap-2">
				<span class="font-semibold text-ink-primary" data-testid="trajectory-active-label">
					{selectedPoint.label}
				</span>
				{#if selectedPoint.isLive}
					<span class="text-[10px] font-semibold uppercase tracking-wide px-1.5 py-0.5 rounded bg-accent-tint text-accent-pop">
						Live
					</span>
				{/if}
			</div>

			<div class="flex flex-wrap items-center gap-x-4 gap-y-1 tabular-nums">
				<span>
					<span class="text-ink-muted">Net Worth:</span>
					<strong
						data-testid="trajectory-active-net-worth"
						class="ml-1 {selectedPoint.netWorth < -0.005 ? 'text-status-danger' : 'text-ink-primary'}"
					>
						{fmtMoney(selectedPoint.netWorth)}
					</strong>
				</span>
				<span>
					<span class="text-ink-muted">Assets:</span>
					<strong class="ml-1 text-status-good" data-testid="trajectory-active-assets">
						{fmtMoney(selectedPoint.totalAssets)}
					</strong>
				</span>
				<span>
					<span class="text-ink-muted">Debt:</span>
					<strong class="ml-1 text-status-danger" data-testid="trajectory-active-debt">
						{fmtMoney(selectedPoint.totalDebt)}
					</strong>
				</span>
				<span class="hidden md:inline text-[11px] text-ink-muted">
					Cash {fmtMoney(selectedPoint.cashTotal)} · Invest {fmtMoney(selectedPoint.investmentTotal)} · Manual {fmtMoney(selectedPoint.manualAssetsTotal)}
				</span>
			</div>
		</div>
	{/if}

	{#if chartData}
		{#if points.length === 1}
			<p data-testid="trajectory-single-point-note" class="text-[11px] text-ink-muted">
				Showing your live current snapshot. Automated monthly snapshots on the 1st of each month will build your trend line over time.
			</p>
		{/if}

		<div class="w-full overflow-x-auto">
			<svg
				viewBox="0 0 {W} {H}"
				class="w-full min-w-[460px] h-auto select-none overflow-visible"
				role="img"
				aria-label="Net worth trajectory over time"
			>
				<defs>
					<linearGradient id="nwAreaGrad" x1="0" y1="0" x2="0" y2="1">
						<stop offset="0%" stop-color="var(--accent-pop)" stop-opacity="0.18" />
						<stop offset="100%" stop-color="var(--accent-pop)" stop-opacity="0.01" />
					</linearGradient>
				</defs>

				<!-- Gridlines & Y-axis labels -->
				{#each chartData.ticks as tick (tick.y)}
					<line
						x1={PAD_L}
						y1={tick.y}
						x2={W - PAD_R}
						y2={tick.y}
						stroke="var(--border-default)"
						stroke-dasharray="3 3"
						stroke-width="1"
					/>
					<text
						x={PAD_L - 8}
						y={tick.y + 3.5}
						text-anchor="end"
						font-size="10.5"
						fill="var(--text-muted)"
					>
						{tick.label}
					</text>
				{/each}

				{#if chartData.zeroY !== null}
					<line
						x1={PAD_L}
						y1={chartData.zeroY}
						x2={W - PAD_R}
						y2={chartData.zeroY}
						stroke="var(--text-muted)"
						stroke-opacity="0.45"
						stroke-width="1"
					/>
				{/if}

				{#if chartData.nwAreaPath}
					<path d={chartData.nwAreaPath} fill="url(#nwAreaGrad)" />
				{/if}

				<!-- Historical solid lines -->
				{#if chartData.assetsHistPath}
					<path
						d={chartData.assetsHistPath}
						fill="none"
						stroke="var(--status-good)"
						stroke-width="2"
						stroke-linecap="round"
						stroke-linejoin="round"
					/>
				{/if}
				{#if chartData.debtHistPath}
					<path
						d={chartData.debtHistPath}
						fill="none"
						stroke="var(--status-danger)"
						stroke-width="2"
						stroke-linecap="round"
						stroke-linejoin="round"
					/>
				{/if}
				{#if chartData.nwHistPath}
					<path
						d={chartData.nwHistPath}
						fill="none"
						stroke="var(--accent-pop)"
						stroke-width="2.75"
						stroke-linecap="round"
						stroke-linejoin="round"
					/>
				{/if}

				<!-- Dashed live segment into Current -->
				{#if chartData.assetsLivePath}
					<path
						d={chartData.assetsLivePath}
						fill="none"
						stroke="var(--status-good)"
						stroke-width="2"
						stroke-dasharray="5 4"
						stroke-linecap="round"
					/>
				{/if}
				{#if chartData.debtLivePath}
					<path
						d={chartData.debtLivePath}
						fill="none"
						stroke="var(--status-danger)"
						stroke-width="2"
						stroke-dasharray="5 4"
						stroke-linecap="round"
					/>
				{/if}
				{#if chartData.nwLivePath}
					<path
						d={chartData.nwLivePath}
						fill="none"
						stroke="var(--accent-pop)"
						stroke-width="2.75"
						stroke-dasharray="5 4"
						stroke-linecap="round"
					/>
				{/if}

				<!-- Interactive point columns & markers -->
				{#each chartData.coords as c, idx (c.point.month + '-' + idx)}
					{@const isSelected = activeIndex === idx}
					{#if isSelected}
						<line
							x1={c.x}
							y1={PAD_T}
							x2={c.x}
							y2={H - PAD_B}
							stroke="var(--border-default)"
							stroke-width="1.25"
						/>
					{/if}

					<circle
						cx={c.x}
						cy={c.yAssets}
						r={isSelected ? 4 : 3}
						fill="var(--status-good)"
						stroke="var(--bg-surface)"
						stroke-width="1.5"
					/>
					<circle
						cx={c.x}
						cy={c.yDebt}
						r={isSelected ? 4 : 3}
						fill="var(--status-danger)"
						stroke="var(--bg-surface)"
						stroke-width="1.5"
					/>
					{#if c.point.isLive}
						<circle
							cx={c.x}
							cy={c.yNetWorth}
							r="8"
							fill="var(--accent-pop)"
							fill-opacity="0.16"
						/>
					{/if}
					<circle
						cx={c.x}
						cy={c.yNetWorth}
						r={isSelected || c.point.isLive ? 4.75 : 3.5}
						fill="var(--accent-pop)"
						stroke="var(--bg-surface)"
						stroke-width="1.75"
					/>

					<text
						x={c.x}
						y={H - 12}
						text-anchor="middle"
						font-size="10.5"
						font-weight={c.point.isLive || isSelected ? '600' : '400'}
						fill={c.point.isLive ? 'var(--accent-pop)' : 'var(--text-muted)'}
					>
						{c.point.label}
					</text>

					<circle
						cx={c.x}
						cy={c.yNetWorth}
						r="16"
						fill="transparent"
						role="button"
						tabindex="0"
						data-testid="trajectory-point-{idx}"
						aria-label="{c.point.label}: Net Worth {fmtMoney(c.point.netWorth)}, Assets {fmtMoney(c.point.totalAssets)}, Debt {fmtMoney(c.point.totalDebt)}"
						class="cursor-pointer focus:outline-none"
						onmouseenter={() => (activeIndex = idx)}
						onfocus={() => (activeIndex = idx)}
						onclick={() => (activeIndex = idx)}
						onkeydown={(e) => {
							if (e.key === 'Enter' || e.key === ' ') {
								e.preventDefault();
								activeIndex = idx;
							}
						}}
					/>
				{/each}
			</svg>
		</div>
	{:else}
		<p class="text-xs text-ink-muted py-6 text-center">No balance history available yet.</p>
	{/if}
</section>

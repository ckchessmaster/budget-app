<script lang="ts">
	import { theme } from '$lib/stores/theme.svelte';
	import { auth } from '$lib/stores/auth.svelte';
	import WorkspaceSwitcher from '$lib/components/WorkspaceSwitcher.svelte';
	import type { MonthSummary } from '$lib/types/budget';
	import type { SolvencyReport } from '$lib/types/transaction';
	import SolvencyPopover from './SolvencyPopover.svelte';

	interface Props {
		currentMonth: string; // YYYY-MM
		summary: MonthSummary | null;
		solvency?: SolvencyReport | null;
		accountCount?: number;
		toReviewCount?: number;
		orphanedRulesCount?: number;
		unreviewedReceiptsCount?: number;
		isOffline?: boolean;
		queuedCount?: number;
		syncing?: boolean;
		isDrawerOpen?: boolean;
		movesCount?: number;
		onSyncNow?: () => void;
		onMonthChange: (newMonth: string) => void;
		onOpenCatchUp?: () => void;
		onOpenMoves?: () => void;
		onToggleTransactionsDrawer?: () => void;
		onSignOut?: () => void;
	}

	let {
		currentMonth,
		summary,
		solvency = null,
		accountCount,
		toReviewCount = 0,
		orphanedRulesCount = 0,
		unreviewedReceiptsCount = 0,
		isOffline = false,
		queuedCount = 0,
		syncing = false,
		isDrawerOpen = false,
		movesCount = 0,
		onSyncNow,
		onMonthChange,
		onOpenCatchUp,
		onOpenMoves,
		onToggleTransactionsDrawer,
		onSignOut
	}: Props = $props();

	let thisMonth = $derived.by(() => {
		const now = new Date();
		return `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}`;
	});

	let monthLabel = $derived.by(() => {
		const [y, m] = currentMonth.split('-').map(Number);
		if (!y || !m) return currentMonth;
		return new Date(Date.UTC(y, m - 1, 1)).toLocaleDateString('en-US', {
			month: 'short',
			year: 'numeric',
			timeZone: 'UTC'
		});
	});

	function shiftMonth(delta: number) {
		const [y, m] = currentMonth.split('-').map(Number);
		const d = new Date(Date.UTC(y, m - 1 + delta, 1));
		const next = `${d.getUTCFullYear()}-${String(d.getUTCMonth() + 1).padStart(2, '0')}`;
		onMonthChange(next);
	}

	function fmt(n: number): string {
		return Math.abs(n).toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		});
	}

	function fmtSigned(n: number): string {
		const formatted = fmt(n);
		if (n < -0.005) return `-$${formatted}`;
		if (n > 0.005) return `+$${formatted}`;
		return `$${formatted}`;
	}

	let rtaOpen = $state(false);
	let rtaContainerEl = $state<HTMLDivElement | null>(null);
	let rtaTriggerEl = $state<HTMLButtonElement | null>(null);

	$effect(() => {
		if (!rtaOpen) return;

		function handlePointerDown(e: PointerEvent) {
			if (rtaContainerEl && e.target instanceof Node && !rtaContainerEl.contains(e.target)) {
				rtaOpen = false;
			}
		}

		function handleKeyDown(e: KeyboardEvent) {
			if (e.key === 'Escape') {
				e.preventDefault();
				rtaOpen = false;
				rtaTriggerEl?.focus();
			}
		}

		window.addEventListener('pointerdown', handlePointerDown);
		window.addEventListener('keydown', handleKeyDown);
		return () => {
			window.removeEventListener('pointerdown', handlePointerDown);
			window.removeEventListener('keydown', handleKeyDown);
		};
	});

	let rolloverAdj = $derived(summary?.rolloverAdjustment ?? 0);
	let savingsDraws = $derived(summary?.totalSavingsDraws ?? 0);

	let readyState = $derived.by(() => {
		const val = summary?.readyToAssign ?? 0;
		if (Math.abs(val) < 0.005) return 'balanced';
		return val > 0 ? 'unassigned' : 'overassigned';
	});
</script>

<header
	data-testid="budget-header"
	style="padding-top: env(safe-area-inset-top, 0px);"
	class="sticky top-0 z-30 w-full bg-surface border-b border-border shrink-0 select-none"
>
	<div class="max-w-[1440px] mx-auto px-3 sm:px-6 py-2 flex flex-wrap items-center justify-between gap-x-2 gap-y-2 xl:flex-nowrap xl:gap-3">
		<!-- Group 1: Brand & Workspace Switcher -->
		<div class="order-1 flex items-center gap-1.5 sm:gap-3 min-w-0 flex-1 xl:flex-none">
			<a href="/budget" class="flex items-center gap-2 shrink-0 group">
				<img
					src="/icons/icon-192.png"
					alt="Kingdon Finance"
					class="w-7 h-7 rounded-lg object-cover transition-opacity group-hover:opacity-90"
				/>
				<span class="hidden sm:inline text-sm font-bold tracking-tight text-ink-primary">
					Kingdon Finance
				</span>
			</a>

			<WorkspaceSwitcher />
		</div>

		<!-- Band 2 (< xl) / Middle (xl+): Month Selector, Left to Budget / Offline / Sync, Solvency & Catch Up -->
		<div class="order-3 basis-full flex flex-wrap items-center justify-between gap-x-2 gap-y-2 xl:contents">
			<div
				data-testid="month-selector-group"
				class="order-1 xl:order-2 flex items-center gap-1.5 shrink-0"
			>
				<div class="inline-flex items-center rounded-lg border border-border bg-subtle p-0.5 shrink-0">
					<button
						type="button"
						aria-label="Previous month"
						data-testid="prev-month-btn"
						onclick={() => shiftMonth(-1)}
						class="rounded-md px-2 py-1 text-sm leading-none text-ink-secondary hover:bg-surface-hover hover:text-ink-primary transition-colors"
					>
						&lsaquo;
					</button>
					<span
						data-testid="month-label"
						class="text-[13px] font-semibold text-ink-primary px-1.5 sm:px-2 min-w-[74px] sm:min-w-[84px] text-center"
					>
						{monthLabel}
					</span>
					<button
						type="button"
						aria-label="Next month"
						data-testid="next-month-btn"
						onclick={() => shiftMonth(1)}
						class="rounded-md px-2 py-1 text-sm leading-none text-ink-secondary hover:bg-surface-hover hover:text-ink-primary transition-colors"
					>
						&rsaquo;
					</button>
				</div>

				{#if currentMonth !== thisMonth}
					<button
						type="button"
						data-testid="today-month-btn"
						onclick={() => onMonthChange(thisMonth)}
						class="inline-flex rounded-lg border border-border bg-subtle hover:bg-surface-hover px-2 py-1 text-xs font-medium text-ink-secondary hover:text-ink-primary transition-colors shrink-0"
					>
						Today
					</button>
				{/if}
			</div>

			<div class="order-3 sm:order-2 basis-full sm:basis-auto xl:order-3 xl:mr-auto flex flex-wrap items-center gap-1.5 sm:gap-2 shrink-0">
				<div class="relative shrink-0" bind:this={rtaContainerEl}>
					<button
						type="button"
						bind:this={rtaTriggerEl}
						data-testid="ready-to-assign-banner"
						data-tip-anchor="budget-summary"
						aria-haspopup={summary ? 'dialog' : undefined}
						aria-expanded={summary ? rtaOpen : undefined}
						aria-controls={summary ? 'ready-to-assign-popover-panel' : undefined}
						disabled={!summary}
						onclick={() => {
							if (summary) rtaOpen = !rtaOpen;
						}}
						class="inline-flex items-center gap-1.5 whitespace-nowrap rounded-full px-3 py-1 text-[13px] font-medium transition-opacity hover:opacity-90 disabled:opacity-100 {readyState === 'balanced'
							? 'bg-status-good-bg text-status-good'
							: readyState === 'unassigned'
								? 'bg-accent-tint text-accent-pop'
								: 'bg-status-danger-bg text-status-danger'}"
					>
						{#if readyState === 'balanced'}
							<span class="tabular-nums font-bold">$0.00</span>
							<span>left to budget</span>
						{:else if readyState === 'unassigned'}
							<span class="tabular-nums font-bold">${fmt(summary?.readyToAssign ?? 0)}</span>
							<span>left to budget</span>
						{:else}
							<span class="tabular-nums font-bold">-${fmt(summary?.readyToAssign ?? 0)}</span>
							<span>over-budgeted</span>
						{/if}
						{#if summary}
							<svg
								class="w-3 h-3 shrink-0 opacity-75 transition-transform {rtaOpen ? 'rotate-180' : ''}"
								viewBox="0 0 24 24"
								fill="none"
								stroke="currentColor"
								stroke-width="2"
								aria-hidden="true"
							>
								<path d="m6 9 6 6 6-6" />
							</svg>
						{/if}
					</button>

					{#if rtaOpen && summary}
						<div
							id="ready-to-assign-popover-panel"
							role="dialog"
							aria-label="Left to budget breakdown"
							data-testid="ready-to-assign-popover-panel"
							class="fixed inset-x-3 mt-2 sm:absolute sm:inset-x-auto sm:left-0 sm:w-72 z-40 rounded-xl border border-border bg-surface shadow-lg p-3.5 text-[13px] text-ink-primary"
						>
							<h3 class="font-semibold text-ink-primary mb-2.5">Left to Budget Breakdown</h3>
							<div class="space-y-1.5">
								<div class="flex items-center justify-between gap-2">
									<span class="text-ink-secondary">Planned Income</span>
									<span class="tabular-nums font-semibold text-ink-primary">
										${fmt(summary.totalIncomeExpected)}
									</span>
								</div>
								{#if savingsDraws >= 0.005}
									<div class="flex items-center justify-between gap-2">
										<span class="text-ink-secondary">Savings Draws</span>
										<span class="tabular-nums font-semibold text-status-good">
											+${fmt(savingsDraws)}
										</span>
									</div>
								{/if}
								<div class="flex items-center justify-between gap-2">
									<span class="text-ink-secondary">Planned Budget</span>
									<span class="tabular-nums font-semibold text-ink-primary">
										-${fmt(summary.totalAllocated)}
									</span>
								</div>
								{#if Math.abs(rolloverAdj) >= 0.005}
									<div class="flex items-center justify-between gap-2">
										<span class="text-ink-secondary">Prior Month Rollover</span>
										<span
											class="tabular-nums font-semibold {rolloverAdj > 0
												? 'text-status-good'
												: 'text-status-danger'}"
										>
											{fmtSigned(rolloverAdj)}
										</span>
									</div>
								{/if}
								<div class="border-t border-border my-2"></div>
								<div class="flex items-center justify-between gap-2">
									<span class="font-medium text-ink-primary">
										{readyState === 'overassigned' ? 'Over-Budgeted' : 'Left to Budget'}
									</span>
									<span
										class="tabular-nums font-bold {readyState === 'balanced'
											? 'text-status-good'
											: readyState === 'unassigned'
												? 'text-accent-pop'
												: 'text-status-danger'}"
									>
										{summary.readyToAssign < -0.005 ? '-' : ''}${fmt(summary.readyToAssign)}
									</span>
								</div>
							</div>
							{#if Math.abs(rolloverAdj) >= 0.005}
								<p class="mt-2.5 pt-2 border-t border-border text-xs text-ink-muted leading-snug">
									Includes net sweeps and deficit deductions carried from a closed prior month.
								</p>
							{/if}
							{#if movesCount > 0 && onOpenMoves}
								<div class="mt-2.5 pt-2 border-t border-border">
									<button
										type="button"
										data-testid="popover-view-moves-btn"
										onclick={() => {
											rtaOpen = false;
											onOpenMoves();
										}}
										class="text-xs font-semibold text-accent-pop hover:underline"
									>
										View Budget Moves ({movesCount}) &rarr;
									</button>
								</div>
							{/if}
						</div>
					{/if}
				</div>

				{#if isOffline}
					<span class="text-xs px-2 py-0.5 rounded-full bg-status-warn-bg text-status-warn font-medium">
						Offline
					</span>
				{/if}

				{#if queuedCount > 0 && onSyncNow}
					<button
						type="button"
						data-tip-anchor="budget-sync"
						onclick={onSyncNow}
						disabled={syncing || isOffline}
						class="text-xs px-2.5 py-1 rounded-lg bg-accent-pop text-accent-primary-text font-semibold disabled:opacity-50 hover:opacity-90 transition-opacity"
					>
						{syncing ? 'Syncing...' : `Sync (${queuedCount})`}
					</button>
				{/if}
			</div>

			<div class="order-2 sm:order-3 xl:order-4 flex flex-wrap items-center justify-end gap-1.5 sm:gap-2 shrink-0">
				<SolvencyPopover {solvency} {accountCount} />

				{#if toReviewCount > 0}
					<button
						type="button"
						data-testid="catch-up-btn"
						onclick={() => onOpenCatchUp?.()}
						class="inline-flex items-center gap-1.5 whitespace-nowrap rounded-lg bg-accent-pop text-accent-primary-text px-2.5 py-1.5 text-xs font-semibold hover:opacity-90 transition-opacity"
					>
						Catch Up ({toReviewCount})
					</button>
				{/if}
			</div>
		</div>

		<!-- Group 3: Insights, Accounts, Rules, Settings, Theme Toggle, Mobile Drawer Toggle, Sign Out -->
		<div class="order-2 xl:order-5 flex items-center gap-1.5 sm:gap-2 shrink-0 pr-0.5">
			<a
				href="/insights"
				data-testid="insights-nav-link"
				class="hidden md:inline-flex items-center px-2 py-1.5 rounded-lg text-[13px] font-medium text-ink-secondary hover:text-ink-primary hover:bg-surface-hover transition-colors"
			>
				Insights
			</a>
			<a
				href="/accounts"
				class="hidden md:inline-flex items-center px-2 py-1.5 rounded-lg text-[13px] font-medium text-ink-secondary hover:text-ink-primary hover:bg-surface-hover transition-colors"
			>
				Accounts
			</a>
			<a
				href="/rules"
				class="hidden md:inline-flex items-center gap-1.5 px-2 py-1.5 rounded-lg text-[13px] font-medium text-ink-secondary hover:text-ink-primary hover:bg-surface-hover transition-colors"
			>
				<span>Rules</span>
				{#if orphanedRulesCount > 0}
					<span
						data-testid="orphaned-rules-badge"
						title={`${orphanedRulesCount} orphaned categorization ${orphanedRulesCount === 1 ? 'rule' : 'rules'}`}
						class="inline-flex items-center justify-center min-w-[18px] h-[18px] px-1 rounded-full text-[11px] font-bold bg-amber-500 text-white"
					>
						{orphanedRulesCount}
					</span>
				{/if}
			</a>
			<a
				href="/receipts"
				data-testid="receipts-nav-link"
				class="hidden md:inline-flex items-center gap-1.5 px-2 py-1.5 rounded-lg text-[13px] font-medium text-ink-secondary hover:text-ink-primary hover:bg-surface-hover transition-colors"
			>
				<span>Receipts</span>
				{#if unreviewedReceiptsCount > 0}
					<span
						data-testid="unreviewed-receipts-badge"
						title={`${unreviewedReceiptsCount} ${unreviewedReceiptsCount === 1 ? 'receipt needs' : 'receipts need'} review`}
						class="inline-flex items-center justify-center min-w-[18px] h-[18px] px-1 rounded-full text-[11px] font-bold bg-accent-pop text-white"
					>
						{unreviewedReceiptsCount}
					</span>
				{/if}
			</a>

			{#if auth.isPlatformAdmin}
				<a
					href="/admin"
					aria-label="Platform Admin"
					title="Platform Admin"
					data-testid="admin-nav-link"
					class="p-2 rounded-lg border border-border bg-subtle hover:bg-surface-hover text-ink-secondary hover:text-ink-primary transition-colors"
				>
					<svg class="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
						<path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z" />
					</svg>
				</a>
			{/if}

			<a
				href="/settings"
				aria-label="Settings"
				title="Settings"
				data-testid="settings-nav-link"
				class="p-2 rounded-lg border border-border bg-subtle hover:bg-surface-hover text-ink-secondary hover:text-ink-primary transition-colors"
			>
				<svg class="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
					<circle cx="12" cy="12" r="3" />
					<path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z" />
				</svg>
			</a>

			<button
				type="button"
				onclick={() => theme.toggle()}
				aria-label={theme.effective === 'dark' ? 'Switch to light mode' : 'Switch to dark mode'}
				title={theme.effective === 'dark' ? 'Switch to light mode' : 'Switch to dark mode'}
				data-testid="theme-toggle-btn"
				class="p-2 rounded-lg border border-border bg-subtle hover:bg-surface-hover text-ink-secondary hover:text-ink-primary transition-colors"
			>
				{#if theme.effective === 'dark'}
					<svg class="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true">
						<circle cx="12" cy="12" r="4" />
						<path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41" />
					</svg>
				{:else}
					<svg class="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true">
						<path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" />
					</svg>
				{/if}
			</button>

			<button
				type="button"
				data-testid="mobile-transactions-toggle"
				data-tip-anchor="budget-transactions"
				aria-label={isDrawerOpen ? 'Close transactions drawer' : 'Open transactions drawer'}
				aria-expanded={isDrawerOpen}
				aria-controls="mobile-transactions-drawer"
				onclick={() => onToggleTransactionsDrawer?.()}
				class="lg:hidden relative inline-flex items-center justify-center p-2 rounded-lg border border-border bg-subtle hover:bg-surface-hover text-ink-primary transition-colors"
			>
				<svg class="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
					<path d="M8 6h13" />
					<path d="M8 12h13" />
					<path d="M8 18h13" />
					<path d="M3 6h.01" />
					<path d="M3 12h.01" />
					<path d="M3 18h.01" />
				</svg>
				{#if toReviewCount > 0}
					<span class="absolute -top-1.5 -right-1.5 inline-flex items-center justify-center min-w-[18px] h-[18px] px-1 rounded-full text-[10px] font-bold bg-accent-pop text-accent-primary-text">
						{toReviewCount}
					</span>
				{/if}
			</button>

			{#if onSignOut}
				<button
					type="button"
					onclick={onSignOut}
					aria-label="Sign out"
					title="Sign out"
					class="hidden md:inline-flex items-center px-2 py-1.5 rounded-lg text-[13px] font-medium text-ink-secondary hover:text-ink-primary hover:bg-surface-hover transition-colors"
				>
					Sign Out
				</button>
			{/if}
		</div>
	</div>
</header>

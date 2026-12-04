<script lang="ts">
	import type { BudgetReallocation, InlineActivityItem } from '$lib/types/budget';

	export interface CategoryMathBreakdown {
		carryoverBalance: number;
		originalPlanned: number;
		netTransfer: number;
		totalSpent: number;
		remaining: number;
	}

	interface Props {
		transactions: InlineActivityItem[];
		reallocations?: BudgetReallocation[];
		categoryId?: string;
		mathBreakdown?: CategoryMathBreakdown | null;
		incomePlanned?: number | null;
		readOnly?: boolean;
		embedded?: boolean;
		selectedTransactionId?: string | null;
		editLabel?: string;
		onEdit?: () => void;
		onMove?: () => void;
		onSelectTransaction?: (txId: string) => void;
		onUndoReallocation?: (id: string) => Promise<void> | void;
	}

	let {
		transactions,
		reallocations = [],
		categoryId,
		mathBreakdown = null,
		incomePlanned = null,
		readOnly = false,
		embedded = true,
		selectedTransactionId = null,
		editLabel = 'Edit Item',
		onEdit,
		onMove,
		onSelectTransaction,
		onUndoReallocation
	}: Props = $props();

	let undoingId = $state<string | null>(null);

	let sortedTransactions = $derived(
		[...transactions].sort((a, b) => b.date.localeCompare(a.date))
	);

	let showMathSummary = $derived(Boolean(mathBreakdown));

	function fmtShortDate(isoDate: string): string {
		const m = /^(\d{4})-(\d{2})-(\d{2})/.exec(isoDate);
		if (!m) return isoDate;
		const year = Number(m[1]);
		const month = Number(m[2]);
		const day = Number(m[3]);
		const d = new Date(Date.UTC(year, month - 1, day));
		if (Number.isNaN(d.getTime())) return isoDate;
		return d.toLocaleDateString('en-US', {
			month: 'short',
			day: 'numeric',
			timeZone: 'UTC'
		});
	}

	function fmtAmount(amount: number): string {
		const abs = Math.abs(amount).toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		});
		if (amount > 0) return `+$${abs}`;
		if (amount < 0) return `-$${abs}`;
		return `$${abs}`;
	}

	function fmtPlain(amount: number): string {
		const abs = Math.abs(amount).toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		});
		return amount < 0 ? `-$${abs}` : `$${abs}`;
	}

	function moveSourceLabel(r: BudgetReallocation): string {
		if (r.sourceType === 'LEFT_TO_BUDGET') return 'Left to Budget';
		if (r.sourceType === 'SAVINGS_DRAW') return 'Savings / Unreserved Cash';
		return r.fromCategoryName || 'Category';
	}

	async function handleUndo(e: Event, id: string) {
		e.stopPropagation();
		if (!onUndoReallocation || undoingId) return;
		undoingId = id;
		try {
			await onUndoReallocation(id);
		} finally {
			undoingId = null;
		}
	}
</script>

<div
	data-testid="inline-activity-drawer"
	class={embedded
		? 'bg-subtle/70 border-t border-border px-3 sm:px-4 py-3 space-y-2.5'
		: 'mt-2.5 pt-2.5 border-t border-border space-y-2.5'}
>
	{#if !readOnly && (onEdit || onMove)}
		<div class="flex flex-wrap items-center justify-between gap-2">
			{#if incomePlanned !== null && incomePlanned !== undefined}
				<span class="text-xs font-medium text-ink-secondary tabular-nums">
					Planned: {fmtPlain(incomePlanned)}
				</span>
			{:else}
				<span></span>
			{/if}
			<div class="flex items-center gap-2">
				{#if onMove}
					<button
						type="button"
						data-testid="drawer-move-btn"
						onclick={(e) => {
							e.stopPropagation();
							onMove();
						}}
						class="inline-flex items-center rounded-lg border border-border bg-surface hover:bg-surface-hover px-3 py-1.5 min-h-[36px] text-xs sm:text-[13px] font-semibold text-accent-pop transition-colors"
					>
						Move Money
					</button>
				{/if}
				{#if onEdit}
					<button
						type="button"
						data-testid="drawer-edit-btn"
						onclick={(e) => {
							e.stopPropagation();
							onEdit();
						}}
						class="inline-flex items-center rounded-lg border border-border bg-surface hover:bg-surface-hover px-3 py-1.5 min-h-[36px] text-xs sm:text-[13px] font-semibold text-ink-primary transition-colors"
					>
						{editLabel}
					</button>
				{/if}
			</div>
		</div>
	{:else if incomePlanned !== null && incomePlanned !== undefined}
		<div class="text-xs font-medium text-ink-secondary tabular-nums">
			Planned: {fmtPlain(incomePlanned)}
		</div>
	{/if}

	{#if showMathSummary && mathBreakdown}
		<div
			data-testid="inline-math-breakdown"
			class="flex flex-wrap items-center gap-x-2 gap-y-1 rounded-lg border border-border/80 bg-surface/70 px-2.5 py-1.5 text-xs tabular-nums text-ink-secondary"
		>
			{#if Math.abs(mathBreakdown.carryoverBalance) >= 0.005}
				<span>Prior {fmtPlain(mathBreakdown.carryoverBalance)}</span>
				<span class="text-ink-muted">+</span>
			{/if}
			<span>Planned {fmtPlain(mathBreakdown.originalPlanned)}</span>
			{#if Math.abs(mathBreakdown.netTransfer) >= 0.005}
				<span class={mathBreakdown.netTransfer > 0 ? 'text-status-good' : 'text-status-warn'}>
					{mathBreakdown.netTransfer > 0 ? '+' : '−'} Moved {fmtPlain(Math.abs(mathBreakdown.netTransfer))}
				</span>
			{/if}
			<span>− Spent {fmtPlain(mathBreakdown.totalSpent)}</span>
			<span class="text-ink-muted">=</span>
			<span
				class="font-semibold {mathBreakdown.remaining < 0 ? 'text-status-danger' : 'text-ink-primary'}"
			>
				{fmtPlain(mathBreakdown.remaining)}
			</span>
		</div>
	{/if}

	{#if reallocations.length > 0}
		<div data-testid="inline-budget-moves" class="space-y-1">
			<p class="px-2 text-xs font-semibold uppercase tracking-wider text-ink-muted">
				Budget Moves
			</p>
			<ul class="space-y-1">
				{#each reallocations as move (move.id)}
					{@const isInbound = categoryId ? move.toCategoryId === categoryId : true}
					{@const signedAmount = isInbound ? move.amount : -move.amount}
					<li
						data-testid="inline-move-row"
						class="flex items-center justify-between gap-2 rounded-lg border border-border/70 bg-surface/60 px-2.5 py-1.5 text-[13px]"
					>
						<div class="min-w-0 flex-1">
							<div class="flex flex-wrap items-center gap-x-1.5 gap-y-0.5">
								<span class="font-medium text-ink-primary truncate">
									{#if isInbound}
										From {moveSourceLabel(move)}
									{:else}
										To {move.toCategoryName || 'Category'}
									{/if}
								</span>
								<span class="text-xs text-ink-muted">
									· {fmtShortDate(move.createdAt)}
								</span>
							</div>
							{#if move.reason}
								<p class="text-xs text-ink-secondary truncate">{move.reason}</p>
							{/if}
						</div>
						<div class="flex items-center gap-2 shrink-0">
							<span
								class="tabular-nums font-semibold {signedAmount > 0
									? 'text-status-good'
									: 'text-status-warn'}"
							>
								{fmtAmount(signedAmount)}
							</span>
							{#if !readOnly && onUndoReallocation}
								<button
									type="button"
									data-testid="undo-move-btn"
									disabled={undoingId === move.id}
									onclick={(e) => void handleUndo(e, move.id)}
									class="rounded-md border border-border bg-subtle px-2.5 py-1 text-xs font-medium text-ink-secondary hover:bg-surface-hover hover:text-ink-primary disabled:opacity-50 transition-colors"
								>
									{undoingId === move.id ? 'Undoing...' : 'Undo'}
								</button>
							{/if}
						</div>
					</li>
				{/each}
			</ul>
		</div>
	{/if}

	{#if sortedTransactions.length === 0 && reallocations.length === 0}
		<p class="text-[13px] text-ink-muted px-2 py-1">No tracked transactions yet.</p>
	{:else if sortedTransactions.length === 0}
		<p class="text-[13px] text-ink-muted px-2 py-1">No tracked transactions yet.</p>
	{:else}
		<ul class="space-y-1">
			{#each sortedTransactions as tx (tx.id)}
				{@const targetTxId = tx.transactionId ?? tx.id}
				{@const isSelected = selectedTransactionId === targetTxId}
				<li data-testid="inline-activity-row">
					{#if onSelectTransaction}
						<button
							type="button"
							data-testid="inline-activity-btn"
							aria-pressed={isSelected}
							onclick={(e) => {
								e.stopPropagation();
								onSelectTransaction(targetTxId);
							}}
							class="w-full text-left flex items-center justify-between gap-3 px-2.5 py-2.5 sm:py-2 min-h-[44px] sm:min-h-[38px] rounded-lg text-[13px] transition-colors cursor-pointer {isSelected
								? 'bg-accent-tint ring-1 ring-accent-pop/50'
								: 'hover:bg-surface-hover/80 active:bg-surface-hover'}"
						>
							<div class="min-w-0 flex items-center gap-2 truncate">
								<span class="font-medium text-ink-primary truncate">
									{fmtShortDate(tx.date)} · {tx.merchant}
								</span>
								<span class="text-ink-muted max-w-[38%] truncate">({tx.accountName})</span>
								{#if tx.status === 'PENDING'}
									<span class="inline-flex items-center shrink-0 rounded-full bg-status-warn-bg text-status-warn px-2 py-0.5 text-[11px] font-medium">
										Pending
									</span>
									{#if tx.pendingDropped}
										<span
											data-testid="inline-badge-pending-dropped"
											class="inline-flex items-center shrink-0 rounded-full bg-status-danger-bg text-status-danger border border-status-danger/30 px-2 py-0.5 text-[11px] font-medium"
											title="No longer reported as pending by your bank"
										>
											Dropped
										</span>
									{/if}
								{/if}
							</div>
							<div class="flex items-center gap-1.5 shrink-0">
								<span
									class="tabular-nums font-semibold {tx.amount > 0
										? 'text-status-good'
										: tx.amount < 0
											? 'text-ink-primary'
											: 'text-ink-muted'}"
								>
									{fmtAmount(tx.amount)}
								</span>
								<svg
									class="w-3.5 h-3.5 text-ink-muted shrink-0"
									viewBox="0 0 24 24"
									fill="none"
									stroke="currentColor"
									stroke-width="2"
									aria-hidden="true"
								>
									<path d="m9 18 6-6-6-6" />
								</svg>
							</div>
						</button>
					{:else}
						<div class="flex items-center justify-between gap-3 px-2.5 py-2.5 sm:py-2 min-h-[44px] sm:min-h-[38px] rounded-lg text-[13px]">
							<div class="min-w-0 flex items-center gap-2 truncate">
								<span class="font-medium text-ink-primary truncate">
									{fmtShortDate(tx.date)} · {tx.merchant}
								</span>
								<span class="text-ink-muted max-w-[38%] truncate">({tx.accountName})</span>
								{#if tx.status === 'PENDING'}
									<span class="inline-flex items-center shrink-0 rounded-full bg-status-warn-bg text-status-warn px-2 py-0.5 text-[11px] font-medium">
										Pending
									</span>
									{#if tx.pendingDropped}
										<span
											data-testid="inline-badge-pending-dropped"
											class="inline-flex items-center shrink-0 rounded-full bg-status-danger-bg text-status-danger border border-status-danger/30 px-2 py-0.5 text-[11px] font-medium"
											title="No longer reported as pending by your bank"
										>
											Dropped
										</span>
									{/if}
								{/if}
							</div>
							<span
								class="tabular-nums font-semibold shrink-0 {tx.amount > 0
									? 'text-status-good'
									: tx.amount < 0
										? 'text-ink-primary'
										: 'text-ink-muted'}"
							>
								{fmtAmount(tx.amount)}
							</span>
						</div>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
</div>

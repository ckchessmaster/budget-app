<script lang="ts">
	import { onMount } from 'svelte';
	import type { BudgetReallocation } from '$lib/types/budget';

	interface Props {
		isOpen: boolean;
		yearMonth: string; // YYYY-MM
		reallocations: BudgetReallocation[];
		readOnly?: boolean;
		onUndo: (id: string) => Promise<void> | void;
		onUndoBatch: (batchId: string) => Promise<void> | void;
		onClose: () => void;
	}

	let {
		isOpen,
		yearMonth,
		reallocations,
		readOnly = false,
		onUndo,
		onUndoBatch,
		onClose
	}: Props = $props();

	let dialogEl = $state<HTMLDialogElement | null>(null);
	let busyKey = $state<string | null>(null);
	let errorMsg = $state('');

	interface MoveGroup {
		key: string;
		batchId: string | null;
		toCategoryName: string;
		reason: string;
		createdAt: string;
		totalAmount: number;
		legs: BudgetReallocation[];
	}

	let groupedMoves = $derived.by<MoveGroup[]>(() => {
		const groups: MoveGroup[] = [];
		const byBatch = new Map<string, MoveGroup>();

		for (const item of reallocations) {
			if (item.batchId) {
				let existing = byBatch.get(item.batchId);
				if (!existing) {
					existing = {
						key: `batch:${item.batchId}`,
						batchId: item.batchId,
						toCategoryName: item.toCategoryName,
						reason: item.reason,
						createdAt: item.createdAt,
						totalAmount: 0,
						legs: []
					};
					byBatch.set(item.batchId, existing);
					groups.push(existing);
				}
				existing.legs.push(item);
				existing.totalAmount = Math.round((existing.totalAmount + item.amount) * 100) / 100;
			} else {
				groups.push({
					key: `single:${item.id}`,
					batchId: null,
					toCategoryName: item.toCategoryName,
					reason: item.reason,
					createdAt: item.createdAt,
					totalAmount: item.amount,
					legs: [item]
				});
			}
		}

		return groups;
	});

	$effect(() => {
		if (!dialogEl) return;
		if (isOpen) {
			errorMsg = '';
			if (!dialogEl.open) {
				dialogEl.showModal();
			}
		} else if (dialogEl.open) {
			dialogEl.close();
		}
	});

	onMount(() => {
		if (!dialogEl || 'closedBy' in HTMLDialogElement.prototype) return;
		const el = dialogEl;
		let pressedOutside = false;
		const isOutside = (e: PointerEvent) => {
			const r = el.getBoundingClientRect();
			return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom;
		};
		const onDown = (e: PointerEvent) => {
			pressedOutside = el.open && busyKey === null && isOutside(e);
		};
		const onUp = (e: PointerEvent) => {
			if (pressedOutside && el.open && busyKey === null && isOutside(e)) {
				el.close();
			}
			pressedOutside = false;
		};
		el.addEventListener('pointerdown', onDown);
		el.addEventListener('pointerup', onUp);
		return () => {
			el.removeEventListener('pointerdown', onDown);
			el.removeEventListener('pointerup', onUp);
		};
	});

	function formatMonthLabel(ym: string): string {
		const [y, m] = ym.split('-').map(Number);
		if (!y || !m) return ym;
		return new Date(Date.UTC(y, m - 1, 1)).toLocaleDateString('en-US', {
			month: 'short',
			year: 'numeric',
			timeZone: 'UTC'
		});
	}

	function fmtShortDate(isoDate: string): string {
		const m = /^(\d{4})-(\d{2})-(\d{2})/.exec(isoDate);
		if (!m) return isoDate;
		const d = new Date(Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3])));
		if (Number.isNaN(d.getTime())) return isoDate;
		return d.toLocaleDateString('en-US', {
			month: 'short',
			day: 'numeric',
			timeZone: 'UTC'
		});
	}

	function fmt(n: number): string {
		return `$${Math.abs(n).toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		})}`;
	}

	function sourceLabel(r: BudgetReallocation): string {
		if (r.sourceType === 'LEFT_TO_BUDGET') return 'Left to Budget';
		if (r.sourceType === 'SAVINGS_DRAW') return 'Savings / Unreserved Cash';
		return r.fromCategoryName || 'Category';
	}

	async function handleUndoLeg(id: string) {
		if (busyKey) return;
		busyKey = `leg:${id}`;
		errorMsg = '';
		try {
			await onUndo(id);
		} catch (err: any) {
			errorMsg = err?.message || 'Failed to undo budget move.';
		} finally {
			busyKey = null;
		}
	}

	async function handleUndoBatch(batchId: string) {
		if (busyKey) return;
		busyKey = `batch:${batchId}`;
		errorMsg = '';
		try {
			await onUndoBatch(batchId);
		} catch (err: any) {
			errorMsg = err?.message || 'Failed to undo budget moves.';
		} finally {
			busyKey = null;
		}
	}

	function handleNativeClose() {
		if (dialogEl) {
			dialogEl.returnValue = '';
		}
		if (busyKey === null) {
			onClose();
		}
	}

	function handleCancel(e: Event) {
		if (busyKey !== null) {
			e.preventDefault();
		}
	}
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<dialog
	bind:this={dialogEl}
	aria-labelledby="budget-moves-modal-title"
	closedby={busyKey !== null ? 'none' : 'any'}
	data-testid="budget-moves-modal"
	onclose={handleNativeClose}
	oncancel={handleCancel}
	class="m-auto w-[calc(100%-1.5rem)] max-w-lg rounded-2xl border border-border bg-surface p-0 text-ink-primary shadow-2xl max-h-[85dvh] overflow-y-auto"
>
	{#if isOpen}
		<div class="p-6 space-y-4">
			<div class="flex items-start justify-between gap-3 border-b border-border pb-3">
				<div>
					<h1 id="budget-moves-modal-title" class="text-base font-semibold text-ink-primary">
						Budget Moves · {formatMonthLabel(yearMonth)}
					</h1>
					<p class="text-xs text-ink-secondary mt-0.5">
						Inspect or undo cover transfers, Left to Budget allocations, and savings draws.
					</p>
				</div>
				<button
					type="button"
					aria-label="Close modal"
					disabled={busyKey !== null}
					onclick={() => dialogEl?.close()}
					class="rounded-lg p-1 text-ink-muted hover:bg-surface-hover hover:text-ink-primary disabled:opacity-40 transition-colors"
				>
					✕
				</button>
			</div>

			{#if errorMsg}
				<p class="rounded-lg border border-status-danger/30 bg-status-danger-bg px-3 py-2 text-xs text-status-danger">
					{errorMsg}
				</p>
			{/if}

			{#if groupedMoves.length === 0}
				<p class="py-6 text-center text-xs text-ink-muted">
					No budget moves recorded for {formatMonthLabel(yearMonth)}.
				</p>
			{:else}
				<div class="space-y-3">
					{#each groupedMoves as grp (grp.key)}
						{#if grp.legs.length > 1 && grp.batchId}
							<div
								data-testid="moves-batch-card"
								class="rounded-xl border border-border bg-subtle/60 p-3 space-y-2.5"
							>
								<div class="flex items-start justify-between gap-2">
									<div class="min-w-0">
										<p class="text-xs font-semibold text-ink-primary">
											Split move into <span class="text-accent-pop">{grp.toCategoryName}</span>
											<span class="font-mono ml-1 text-status-good">+{fmt(grp.totalAmount)}</span>
										</p>
										<p class="text-[11px] text-ink-muted">
											{fmtShortDate(grp.createdAt)}{grp.reason ? ` · ${grp.reason}` : ''}
										</p>
									</div>
									{#if !readOnly}
										<button
											type="button"
											data-testid="undo-batch-btn"
											disabled={busyKey !== null}
											onclick={() => void handleUndoBatch(grp.batchId!)}
											class="rounded-lg border border-border bg-surface px-2.5 py-1 text-[11px] font-semibold text-ink-primary hover:bg-surface-hover disabled:opacity-50 shrink-0 transition-colors"
										>
											{busyKey === `batch:${grp.batchId}` ? 'Undoing...' : 'Undo All'}
										</button>
									{/if}
								</div>
								<ul class="space-y-1.5 border-t border-border/70 pt-2">
									{#each grp.legs as leg (leg.id)}
										<li
											data-testid="moves-leg-row"
											class="flex items-center justify-between gap-2 text-xs"
										>
											<span class="text-ink-secondary truncate">
												From <span class="text-ink-primary font-medium">{sourceLabel(leg)}</span>
											</span>
											<div class="flex items-center gap-2 shrink-0">
												<span class="font-mono font-semibold text-ink-primary">{fmt(leg.amount)}</span>
												{#if !readOnly}
													<button
														type="button"
														data-testid="undo-leg-btn"
														disabled={busyKey !== null}
														onclick={() => void handleUndoLeg(leg.id)}
														class="rounded-md border border-border bg-surface px-2 py-0.5 text-[11px] text-ink-secondary hover:bg-surface-hover hover:text-ink-primary disabled:opacity-50 transition-colors"
													>
														{busyKey === `leg:${leg.id}` ? 'Undoing...' : 'Undo'}
													</button>
												{/if}
											</div>
										</li>
									{/each}
								</ul>
							</div>
						{:else}
							{@const leg = grp.legs[0]}
							<div
								data-testid="moves-single-row"
								class="flex items-center justify-between gap-3 rounded-xl border border-border bg-subtle/50 px-3 py-2.5 text-xs"
							>
								<div class="min-w-0">
									<p class="font-medium text-ink-primary truncate">
										{sourceLabel(leg)} &rarr; {leg.toCategoryName}
									</p>
									<p class="text-[11px] text-ink-muted truncate">
										{fmtShortDate(leg.createdAt)}{leg.reason ? ` · ${leg.reason}` : ''}
									</p>
								</div>
								<div class="flex items-center gap-2 shrink-0">
									<span class="font-mono font-semibold text-status-good">+{fmt(leg.amount)}</span>
									{#if !readOnly}
										<button
											type="button"
											data-testid="undo-leg-btn"
											disabled={busyKey !== null}
											onclick={() => void handleUndoLeg(leg.id)}
											class="rounded-lg border border-border bg-surface px-2.5 py-1 text-[11px] font-medium text-ink-secondary hover:bg-surface-hover hover:text-ink-primary disabled:opacity-50 transition-colors"
										>
											{busyKey === `leg:${leg.id}` ? 'Undoing...' : 'Undo'}
										</button>
									{/if}
								</div>
							</div>
						{/if}
					{/each}
				</div>
			{/if}

			<div class="flex justify-end pt-1">
				<button
					type="button"
					disabled={busyKey !== null}
					onclick={() => dialogEl?.close()}
					class="rounded-lg border border-border bg-subtle px-4 py-2 text-xs font-medium text-ink-secondary hover:bg-surface-hover hover:text-ink-primary disabled:opacity-40 transition-colors"
				>
					Done
				</button>
			</div>
		</div>
	{/if}
</dialog>

<style>
	dialog:modal {
		overscroll-behavior: contain;
	}
	dialog::backdrop {
		overflow: hidden;
		overscroll-behavior: contain;
		background: rgb(0 0 0 / 0.65);
		backdrop-filter: blur(4px);
	}
</style>

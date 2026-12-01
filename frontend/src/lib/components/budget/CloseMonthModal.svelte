<script lang="ts">
	import { onMount } from 'svelte';
	import type { MonthDeficitPreview } from '$lib/types/budget';

	interface Props {
		yearMonth: string | null; // YYYY-MM when open, null when closed
		isSubmitting?: boolean;
		deficitPreview?: MonthDeficitPreview | null;
		readyToAssign?: number;
		onCancel: () => void;
		onConfirm: (skipRollover: boolean) => Promise<void> | void;
	}

	let {
		yearMonth,
		isSubmitting = false,
		deficitPreview = null,
		readyToAssign = 0,
		onCancel,
		onConfirm
	}: Props = $props();

	let dialogEl = $state<HTMLDialogElement | null>(null);
	let skipRollover = $state(false);

	let isOpen = $derived(yearMonth !== null && yearMonth !== '');

	$effect(() => {
		if (!dialogEl) return;
		if (isOpen) {
			skipRollover = false;
			if (!dialogEl.open) {
				dialogEl.showModal();
			}
		} else if (dialogEl.open) {
			dialogEl.close();
		}
	});

	// Fallback light-dismiss for browsers lacking native <dialog closedby="any">
	onMount(() => {
		if (!dialogEl || 'closedBy' in HTMLDialogElement.prototype) return;
		const el = dialogEl;
		let pressedOutside = false;
		const isOutside = (e: PointerEvent) => {
			const r = el.getBoundingClientRect();
			return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom;
		};
		const onDown = (e: PointerEvent) => {
			pressedOutside = el.open && !isSubmitting && isOutside(e);
		};
		const onUp = (e: PointerEvent) => {
			if (pressedOutside && el.open && !isSubmitting && isOutside(e)) {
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

	function fmt(n: number): string {
		return `$${Math.abs(n).toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		})}`;
	}

	function handleNativeClose() {
		if (dialogEl) {
			dialogEl.returnValue = '';
		}
		if (!isSubmitting) {
			onCancel();
		}
	}

	function handleCancel(e: Event) {
		if (isSubmitting) {
			e.preventDefault();
		}
	}
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<dialog
	bind:this={dialogEl}
	aria-labelledby="close-month-modal-title"
	closedby={isSubmitting ? 'none' : 'any'}
	data-testid="close-month-modal"
	onclose={handleNativeClose}
	oncancel={handleCancel}
	class="m-auto w-[calc(100%-1.5rem)] max-w-md rounded-2xl border border-border bg-surface p-0 text-ink-primary shadow-2xl max-h-[90dvh] overflow-y-auto"
>
	{#if yearMonth}
		<div class="p-6 space-y-4">
			<div class="flex items-start justify-between gap-3 border-b border-border pb-3">
				<h1 id="close-month-modal-title" class="text-base font-semibold text-ink-primary">
					Close {formatMonthLabel(yearMonth)}?
				</h1>
				<button
					type="button"
					aria-label="Close modal"
					disabled={isSubmitting}
					onclick={() => dialogEl?.close()}
					class="rounded-lg p-1 text-ink-muted hover:bg-surface-hover hover:text-ink-primary disabled:opacity-40 transition-colors"
				>
					✕
				</button>
			</div>

			<p class="text-xs text-ink-secondary leading-relaxed">
				Closing <strong class="text-ink-primary">{formatMonthLabel(yearMonth)}</strong> locks its categories,
				planned amounts, and transactions against edits. You can reopen it later if needed.
			</p>

			{#if !skipRollover && deficitPreview && deficitPreview.totalDeficit > 0.005}
				<div
					data-testid="close-month-deficit-preview"
					class="rounded-xl border border-status-warn/35 bg-status-warn-bg/70 p-3 text-xs space-y-1.5"
				>
					<p class="font-semibold text-status-warn">
						Uncovered overspending: {fmt(deficitPreview.totalDeficit)}
					</p>
					<ul class="space-y-0.5 text-[11px] text-ink-secondary">
						{#if deficitPreview.totalCashDeficit > 0.005}
							<li>
								• <span class="font-mono font-semibold text-ink-primary">-{fmt(deficitPreview.totalCashDeficit)}</span> cash deficit deducted from next month's Left to Budget
							</li>
						{/if}
						{#if deficitPreview.totalCCDeficit > 0.005}
							<li>
								• <span class="font-mono font-semibold text-ink-primary">{fmt(deficitPreview.totalCCDeficit)}</span> credit card deficit creates a Credit Card Debt Interlock next month
							</li>
						{/if}
					</ul>
					{#if readyToAssign > 0.005}
						<p class="text-[11px] text-ink-muted">
							Note: You still have {fmt(readyToAssign)} in Left to Budget available to cover before closing.
						</p>
					{/if}
				</div>
			{/if}

			<label
				for="close-without-rollover"
				class="flex items-start gap-2.5 rounded-xl border border-border bg-subtle px-3.5 py-3 text-xs cursor-pointer hover:bg-surface-hover transition-colors"
			>
				<input
					id="close-without-rollover"
					data-testid="close-without-rollover-checkbox"
					type="checkbox"
					disabled={isSubmitting}
					bind:checked={skipRollover}
					class="mt-0.5 rounded border-border bg-canvas accent-accent-pop"
				/>
				<span class="space-y-1">
					<span class="block font-semibold text-ink-primary">
						Close without rollover (lock only)
					</span>
					<span class="block text-[11px] text-ink-secondary leading-snug">
						Locks the month without sweeping unspent budgets to Left to Budget, rolling over fund balances, or creating deficit deductions in the next month.
					</span>
				</span>
			</label>

			<div class="flex items-center justify-end gap-2 pt-1">
				<button
					type="button"
					disabled={isSubmitting}
					onclick={() => dialogEl?.close()}
					class="rounded-lg border border-border bg-subtle px-3.5 py-2 text-xs font-medium text-ink-secondary hover:bg-surface-hover hover:text-ink-primary disabled:opacity-40 transition-colors"
				>
					Cancel
				</button>
				<button
					type="button"
					data-testid="confirm-close-month-btn"
					disabled={isSubmitting}
					onclick={() => void onConfirm(skipRollover)}
					class="rounded-lg bg-accent-primary px-4 py-2 text-xs font-semibold text-accent-primary-text hover:opacity-90 disabled:opacity-50 transition-opacity"
				>
					{#if isSubmitting}
						Closing...
					{:else if skipRollover}
						Close (No Rollover)
					{:else}
						Close &amp; Roll Over
					{/if}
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

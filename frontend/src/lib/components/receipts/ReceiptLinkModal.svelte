<script lang="ts">
	import { onMount } from 'svelte';
	import { linkReceipt, type ReceiptDTO } from '$lib/api/receipts';
	import { fetchAllTransactions } from '$lib/api/transactions';
	import type { TransactionItemModel } from '$lib/types/transaction';

	interface Props {
		open: boolean;
		receipt: ReceiptDTO | null;
		accountsById?: Record<string, string>;
		onClose: () => void;
		onLinked: (updated: ReceiptDTO) => void;
	}

	let { open, receipt, accountsById = {}, onClose, onLinked }: Props = $props();

	let dialogEl = $state<HTMLDialogElement | null>(null);
	let loading = $state(false);
	let isSubmitting = $state(false);
	let errorMsg = $state('');
	let search = $state('');
	let candidates = $state<TransactionItemModel[]>([]);
	let selectedIds = $state<string[]>([]);

	async function loadCandidates(r: ReceiptDTO) {
		loading = true;
		errorMsg = '';
		selectedIds = [...r.linked_transaction_ids];
		try {
			const res = await fetchAllTransactions();
			candidates = res.items.filter(
				(tx) =>
					tx.amount < 0 &&
					!tx.isTransfer &&
					(!tx.linkedReceiptIds?.length || r.linked_transaction_ids.includes(tx.id))
			);
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to load bank transactions';
		} finally {
			loading = false;
		}
	}

	let lastReceiptId = $state('');
	$effect(() => {
		if (!dialogEl) return;
		if (open && receipt) {
			if (receipt.id !== lastReceiptId) {
				lastReceiptId = receipt.id;
				void loadCandidates(receipt);
			}
			if (!dialogEl.open && typeof dialogEl.showModal === 'function') {
				dialogEl.showModal();
			} else if (!dialogEl.open) {
				dialogEl.setAttribute('open', '');
			}
		} else {
			lastReceiptId = '';
			if (dialogEl.open) {
				if (typeof dialogEl.close === 'function') dialogEl.close();
				else dialogEl.removeAttribute('open');
			}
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
			pressedOutside = el.open && !isSubmitting && isOutside(e);
		};
		const onUp = (e: PointerEvent) => {
			if (pressedOutside && el.open && !isSubmitting && isOutside(e)) el.close();
			pressedOutside = false;
		};
		el.addEventListener('pointerdown', onDown);
		el.addEventListener('pointerup', onUp);
		return () => {
			el.removeEventListener('pointerdown', onDown);
			el.removeEventListener('pointerup', onUp);
		};
	});

	let filteredCandidates = $derived.by(() => {
		const q = search.trim().toLowerCase();
		if (!q) return candidates;
		return candidates.filter((tx) => {
			const accountName = accountsById[tx.accountId] || '';
			const name = `${tx.merchantClean || ''} ${tx.merchantRaw} ${accountName}`.toLowerCase();
			return (
				name.includes(q) ||
				tx.transactionDate.includes(q) ||
				Math.abs(tx.amount).toFixed(2).includes(q)
			);
		});
	});

	let selectedTotal = $derived(
		candidates
			.filter((tx) => selectedIds.includes(tx.id))
			.reduce((sum, tx) => sum + Math.abs(tx.amount), 0)
	);

	function toggleSelection(id: string) {
		if (selectedIds.includes(id)) {
			selectedIds = selectedIds.filter((x) => x !== id);
			return;
		}
		if (selectedIds.length >= 3) return;
		selectedIds = [...selectedIds, id];
	}

	async function handleSubmit(e: SubmitEvent) {
		e.preventDefault();
		if (!receipt || selectedIds.length === 0 || selectedIds.length > 3) return;
		isSubmitting = true;
		errorMsg = '';
		try {
			const updated = await linkReceipt(receipt.id, selectedIds);
			onLinked(updated);
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to link transactions';
		} finally {
			isSubmitting = false;
		}
	}

	function handleNativeClose() {
		if (dialogEl) dialogEl.returnValue = '';
		if (!isSubmitting) onClose();
	}

	function handleCancel(e: Event) {
		if (isSubmitting) e.preventDefault();
	}
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<dialog
	bind:this={dialogEl}
	aria-labelledby="receipt-link-modal-title"
	closedby={isSubmitting ? 'none' : 'any'}
	data-testid="receipt-link-modal"
	onclose={handleNativeClose}
	oncancel={handleCancel}
	class="m-auto w-[calc(100%-1.5rem)] max-w-xl rounded-2xl border border-border bg-surface p-0 text-ink-primary shadow-2xl max-h-[90dvh] overflow-y-auto"
>
	{#if open && receipt}
		{@const isChangingMatch = receipt.linked_transaction_ids.length > 0}
		<form onsubmit={handleSubmit} class="p-5 sm:p-6 space-y-4">
			<div class="flex items-start justify-between gap-3 border-b border-border pb-3">
				<div>
					<h1 id="receipt-link-modal-title" class="text-base font-semibold text-ink-primary">
						{isChangingMatch ? 'Change Linked Bank Charge(s)' : 'Link Receipt to Bank Charge(s)'}
					</h1>
					<p class="text-xs text-ink-secondary mt-0.5">
						Select 1 to 3 bank charges for <strong class="text-ink-primary">{receipt.merchant_name}</strong>
						{#if receipt.total_amount}
							(Receipt total: <strong class="font-mono">${Number(receipt.total_amount).toFixed(2)}</strong>)
						{/if}
					</p>
				</div>
				<button
					type="button"
					aria-label="Close modal"
					disabled={isSubmitting}
					onclick={() => (typeof dialogEl?.close === 'function' ? dialogEl.close() : onClose())}
					class="rounded-lg p-1 text-ink-muted hover:bg-surface-hover hover:text-ink-primary"
				>
					✕
				</button>
			</div>

			{#if errorMsg}
				<div role="alert" class="rounded-xl border border-status-danger/40 bg-status-danger-bg px-3 py-2 text-xs text-status-danger">
					{errorMsg}
				</div>
			{/if}

			<div class="flex items-center justify-between gap-2 rounded-xl border border-border bg-subtle px-3 py-2 text-xs">
				<span>Selected ({selectedIds.length}/3): <strong class="font-mono">${selectedTotal.toFixed(2)}</strong></span>
				{#if receipt.total_amount}
					{@const diff = selectedTotal - Number(receipt.total_amount)}
					<span class="font-mono {Math.abs(diff) < 0.01 ? 'text-status-good' : 'text-status-warn'}">
						Delta: {diff >= 0 ? '+' : '-'}${Math.abs(diff).toFixed(2)}
					</span>
				{/if}
			</div>

			{#if isChangingMatch}
				<div
					data-testid="change-match-notice"
					class="rounded-xl border border-status-warn/40 bg-status-warn-bg/60 px-3 py-2 text-xs text-ink-primary"
				>
					{#if receipt.splits_applied}
						Any previously linked charge you remove keeps its existing category or splits. Review it on Budget if needed.
					{:else}
						Any previously linked charge you remove will be skipped by future auto-matches and keeps its existing category.
					{/if}
				</div>
			{/if}

			<input
				type="search"
				bind:value={search}
				placeholder="Filter by merchant, account, date, or amount..."
				class="w-full rounded-lg border border-border bg-canvas px-3 py-2 text-xs text-ink-primary"
			/>

			<div class="max-h-72 overflow-y-auto divide-y divide-border rounded-xl border border-border bg-canvas">
				{#if loading}
					<p class="p-4 text-center text-xs text-ink-secondary">Loading bank charges...</p>
				{:else if filteredCandidates.length === 0}
					<p class="p-4 text-center text-xs text-ink-secondary">No unlinked expense transactions match.</p>
				{:else}
					{#each filteredCandidates as tx (tx.id)}
						{@const checked = selectedIds.includes(tx.id)}
						{@const disabled = !checked && selectedIds.length >= 3}
						{@const isCurrentlyLinked = receipt.linked_transaction_ids.includes(tx.id)}
						{@const accountName = accountsById[tx.accountId]}
						{@const showRawDesc = Boolean(tx.merchantClean && tx.merchantRaw && tx.merchantRaw !== tx.merchantClean)}
						<label class="flex items-center justify-between gap-3 px-3 py-2.5 text-xs cursor-pointer hover:bg-surface-hover {disabled ? 'opacity-50' : ''}">
							<div class="flex items-center gap-2.5 min-w-0">
								<input
									type="checkbox"
									{checked}
									{disabled}
									onchange={() => toggleSelection(tx.id)}
									class="rounded border-border accent-accent-pop"
								/>
								<div class="min-w-0">
									<div class="flex flex-wrap items-center gap-1.5">
										<span class="font-medium text-ink-primary truncate">
											{tx.merchantClean || tx.merchantRaw}
										</span>
										{#if isCurrentlyLinked}
											<span class="inline-flex items-center px-1.5 py-0.5 rounded bg-accent-tint text-accent-pop border border-accent-pop/30 text-[10px] font-semibold">
												Currently linked
											</span>
										{/if}
										{#if accountName}
											<span class="inline-flex items-center px-1.5 py-0.5 rounded bg-subtle border border-border text-[10px] text-ink-secondary">
												{accountName}
											</span>
										{/if}
									</div>
									{#if showRawDesc}
										<div class="text-[11px] text-ink-muted truncate">{tx.merchantRaw}</div>
									{/if}
									<div class="text-[11px] text-ink-secondary">
										{tx.transactionDate} · {tx.status}
									</div>
								</div>
							</div>
							<span class="font-mono font-semibold text-ink-primary shrink-0">
								-${Math.abs(tx.amount).toFixed(2)}
							</span>
						</label>
					{/each}
				{/if}
			</div>

			<div class="flex items-center justify-end gap-2 border-t border-border pt-3">
				<button
					type="button"
					disabled={isSubmitting}
					onclick={() => (typeof dialogEl?.close === 'function' ? dialogEl.close() : onClose())}
					class="px-3.5 py-2 rounded-lg text-xs font-medium border border-border bg-subtle hover:bg-surface-hover"
				>
					Cancel
				</button>
				<button
					type="submit"
					disabled={isSubmitting || selectedIds.length === 0}
					class="px-4 py-2 rounded-lg text-xs font-semibold bg-accent-primary text-accent-primary-text hover:opacity-90 disabled:opacity-40"
				>
					{isSubmitting ? 'Saving...' : isChangingMatch ? 'Update Match' : 'Link Charge(s)'}
				</button>
			</div>
		</form>
	{/if}
</dialog>

<style>
	dialog:modal {
		overscroll-behavior: contain;
	}
	dialog::backdrop {
		background: rgba(0, 0, 0, 0.5);
		backdrop-filter: blur(2px);
		overflow: hidden;
		overscroll-behavior: contain;
	}
</style>

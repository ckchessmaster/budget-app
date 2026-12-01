<script lang="ts">
	import { onMount } from 'svelte';
	import {
		applyReceiptSplits,
		type ReceiptDTO,
		type TransactionSplitAssignment
	} from '$lib/api/receipts';
	import type { TransactionItemModel } from '$lib/types/transaction';

	interface CategoryOption {
		id: string;
		name: string;
		groupName: string;
	}

	interface SplitDraftRow {
		key: string;
		transactionId: string;
		description: string;
		amountStr: string; // positive decimal string in UI; converted to match tx.amount sign on submit
		categoryId: string;
	}

	interface Props {
		open: boolean;
		receipt: ReceiptDTO | null;
		transactions: TransactionItemModel[];
		categories: CategoryOption[];
		onClose: () => void;
		onApplied: (updated: ReceiptDTO) => void;
	}

	let {
		open,
		receipt,
		transactions,
		categories,
		onClose,
		onApplied
	}: Props = $props();

	let dialogEl = $state<HTMLDialogElement | null>(null);
	let rows = $state<SplitDraftRow[]>([]);
	let isSubmitting = $state(false);
	let errorMsg = $state('');
	let isClosedMonthError = $state(false);

	function toCents(val: string | number | null | undefined): number {
		if (val == null || val === '') return 0;
		const n = typeof val === 'number' ? val : Number(val);
		if (!Number.isFinite(n)) return 0;
		return Math.round(n * 100);
	}

	function centsToDollars(cents: number): string {
		return (cents / 100).toFixed(2);
	}

	// Allocates totalTargetCents proportionally across baseCents using integer math and assigns
	// any rounding remainder to the largest item so the sum matches totalTargetCents to the cent.
	function allocateProportionalCents(baseCents: number[], totalTargetCents: number): number[] {
		if (baseCents.length === 0) return [];
		const baseSum = baseCents.reduce((acc, c) => acc + c, 0);
		if (baseSum <= 0 || totalTargetCents <= 0) {
			return baseCents.map((c) => Math.max(0, c));
		}

		const allocated = baseCents.map((c) => Math.floor((c * totalTargetCents) / baseSum));
		let remainder = totalTargetCents - allocated.reduce((acc, c) => acc + c, 0);

		let largestIdx = 0;
		for (let i = 1; i < baseCents.length; i++) {
			if (baseCents[i] > baseCents[largestIdx]) {
				largestIdx = i;
			}
		}
		if (remainder !== 0) {
			allocated[largestIdx] = Math.max(0, allocated[largestIdx] + remainder);
		}
		return allocated;
	}

	function initializeDrafts(r: ReceiptDTO, txs: TransactionItemModel[]) {
		errorMsg = '';
		isClosedMonthError = false;
		if (txs.length === 0) {
			rows = [];
			return;
		}

		const txTargets = txs.map((tx) => Math.abs(toCents(tx.amount)));
		const totalTargetCents = txTargets.reduce((acc, c) => acc + c, 0);
		const fallbackCat = categories[0]?.id ?? '';

		if (r.line_items.length === 0) {
			rows = txs.map((tx, idx) => ({
				key: `row-${idx}`,
				transactionId: tx.id,
				description: r.merchant_name || tx.merchantClean || tx.merchantRaw || 'Receipt item',
				amountStr: centsToDollars(Math.abs(toCents(tx.amount))),
				categoryId: fallbackCat
			}));
			return;
		}

		const baseCents = r.line_items.map((it) => Math.max(0, toCents(it.amount)));
		const allocated = allocateProportionalCents(baseCents, totalTargetCents);

		// For multi-package orders, assign items to the first charge until its target is approached,
		// matching single-item charges cleanly when exact (e.g. $30 item + $70 charge).
		const txIds = txs.map((t) => t.id);
		const remainingPerTx = [...txTargets];
		const assignedTxIds: string[] = [];

		for (let i = 0; i < r.line_items.length; i++) {
			const itemCents = allocated[i];
			let chosenIdx = txIds.findIndex((_, idx) => remainingPerTx[idx] === itemCents);
			if (chosenIdx === -1) {
				chosenIdx = remainingPerTx.findIndex((rem) => rem >= itemCents);
			}
			if (chosenIdx === -1) {
				chosenIdx = 0;
			}
			remainingPerTx[chosenIdx] -= itemCents;
			assignedTxIds.push(txIds[chosenIdx]);
		}

		rows = r.line_items.map((it, idx) => ({
			key: it.id || `li-${idx}`,
			transactionId: assignedTxIds[idx] ?? txIds[0],
			description: it.description,
			amountStr: centsToDollars(allocated[idx]),
			categoryId: it.suggested_category_id || fallbackCat
		}));
	}

	let lastInitKey = $state('');
	$effect(() => {
		if (!dialogEl) return;
		if (open && receipt) {
			const key = `${receipt.id}:${transactions.map((t) => t.id).join(',')}`;
			if (key !== lastInitKey) {
				lastInitKey = key;
				initializeDrafts(receipt, transactions);
			}
			if (!dialogEl.open && typeof dialogEl.showModal === 'function') {
				dialogEl.showModal();
			} else if (!dialogEl.open) {
				dialogEl.setAttribute('open', '');
			}
		} else {
			lastInitKey = '';
			if (dialogEl.open) {
				if (typeof dialogEl.close === 'function') {
					dialogEl.close();
				} else {
					dialogEl.removeAttribute('open');
				}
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

	let perTxTotals = $derived.by(() => {
		return transactions.map((tx) => {
			const targetCents = Math.abs(toCents(tx.amount));
			const txRows = rows.filter((r) => r.transactionId === tx.id);
			const allocatedCents = txRows.reduce((acc, r) => acc + toCents(r.amountStr), 0);
			return {
				tx,
				targetCents,
				allocatedCents,
				diffCents: allocatedCents - targetCents,
				rowCount: txRows.length
			};
		});
	});

	let canSubmit = $derived.by(() => {
		if (!receipt || transactions.length === 0 || isSubmitting) return false;
		if (perTxTotals.some((t) => t.rowCount === 0 || t.diffCents !== 0)) return false;
		return rows.every((r) => toCents(r.amountStr) > 0 && r.categoryId !== '');
	});

	function addRow(txId: string) {
		const fallbackCat = categories[0]?.id ?? '';
		rows = [
			...rows,
			{
				key: `custom-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
				transactionId: txId,
				description: '',
				amountStr: '0.00',
				categoryId: fallbackCat
			}
		];
	}

	function removeRow(key: string) {
		rows = rows.filter((r) => r.key !== key);
	}

	function rebalanceTransaction(txId: string) {
		const tx = transactions.find((t) => t.id === txId);
		if (!tx) return;
		const targetCents = Math.abs(toCents(tx.amount));
		const txRowIndexes = rows
			.map((r, idx) => (r.transactionId === txId ? idx : -1))
			.filter((idx) => idx !== -1);
		if (txRowIndexes.length === 0) return;
		const sumOther = txRowIndexes
			.slice(0, -1)
			.reduce((acc, idx) => acc + toCents(rows[idx].amountStr), 0);
		const lastIdx = txRowIndexes[txRowIndexes.length - 1];
		const neededCents = Math.max(0, targetCents - sumOther);
		rows = rows.map((r, idx) =>
			idx === lastIdx ? { ...r, amountStr: centsToDollars(neededCents) } : r
		);
	}

	async function handleSubmit(e: SubmitEvent) {
		e.preventDefault();
		if (!receipt || !canSubmit) return;
		isSubmitting = true;
		errorMsg = '';
		isClosedMonthError = false;

		try {
			const assignments: TransactionSplitAssignment[] = transactions.map((tx) => {
				const isExpense = tx.amount < 0;
				const txRows = rows.filter((r) => r.transactionId === tx.id);
				const splits = txRows.map((r) => {
					const cents = toCents(r.amountStr);
					const signed = isExpense ? -cents : cents;
					return {
						amount: centsToDollars(signed),
						category_id: r.categoryId,
						user_notes: r.description.trim()
					};
				});
				if (splits.length === 1) {
					return {
						transaction_id: tx.id,
						category_id: splits[0].category_id,
						splits
					};
				}
				return {
					transaction_id: tx.id,
					splits
				};
			});

			const updated = await applyReceiptSplits(receipt.id, assignments);
			onApplied(updated);
		} catch (err) {
			const msg = err instanceof Error ? err.message : 'Failed to apply splits';
			errorMsg = msg;
			isClosedMonthError = msg.toLowerCase().includes('closed');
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
	aria-labelledby="receipt-split-modal-title"
	closedby={isSubmitting ? 'none' : 'any'}
	data-testid="receipt-split-modal"
	onclose={handleNativeClose}
	oncancel={handleCancel}
	class="m-auto w-[calc(100%-1.5rem)] max-w-2xl rounded-2xl border border-border bg-surface p-0 text-ink-primary shadow-2xl max-h-[90dvh] overflow-y-auto"
>
	{#if open && receipt}
		<form onsubmit={handleSubmit} class="p-5 sm:p-6 space-y-4">
			<div class="flex items-start justify-between gap-3 border-b border-border pb-3">
				<div>
					<h1 id="receipt-split-modal-title" class="text-base font-semibold text-ink-primary">
						Review &amp; Apply Receipt Splits
					</h1>
					<p class="text-xs text-ink-secondary mt-0.5">
						{receipt.merchant_name} · Receipt Total ${Number(receipt.total_amount ?? 0).toFixed(2)}
						{#if receipt.tax_amount && Number(receipt.tax_amount) > 0}
							(Tax ${Number(receipt.tax_amount).toFixed(2)} proportionally allocated)
						{/if}
					</p>
				</div>
				<button
					type="button"
					aria-label="Close modal"
					disabled={isSubmitting}
					onclick={() => (typeof dialogEl?.close === 'function' ? dialogEl.close() : onClose())}
					class="rounded-lg p-1 text-ink-muted hover:bg-surface-hover hover:text-ink-primary disabled:opacity-40"
				>
					✕
				</button>
			</div>

			{#if errorMsg}
				<div
					role="alert"
					data-testid="split-modal-error"
					class="rounded-xl border border-status-danger/40 bg-status-danger-bg px-3.5 py-2.5 text-xs text-status-danger space-y-1"
				>
					<p class="font-semibold">
						{isClosedMonthError ? 'Closed Budget Month (409)' : 'Could not apply splits'}
					</p>
					<p>{errorMsg}</p>
				</div>
			{/if}

			{#if transactions.length === 0}
				<div class="rounded-xl border border-status-warn/40 bg-status-warn-bg p-3 text-xs text-status-warn">
					Linked bank transaction details could not be loaded. Refresh the page and try again.
				</div>
			{:else}
				<!-- Linked bank charge progress bars -->
				<div
					class="grid grid-cols-1 gap-2.5 {transactions.length >= 3
						? 'sm:grid-cols-3'
						: transactions.length === 2
							? 'sm:grid-cols-2'
							: 'sm:grid-cols-1'}"
				>
					{#each perTxTotals as info (info.tx.id)}
						<div
							class="rounded-xl border p-3 text-xs space-y-1 {info.diffCents === 0 && info.rowCount > 0
								? 'border-status-good/40 bg-status-good-bg/40'
								: 'border-status-warn/40 bg-status-warn-bg/40'}"
						>
							<div class="font-semibold text-ink-primary truncate">
								{info.tx.merchantClean || info.tx.merchantRaw}
							</div>
							<div class="text-[11px] text-ink-secondary">{info.tx.transactionDate}</div>
							<div class="flex items-center justify-between font-mono text-[11px] pt-1">
								<span>Allocated: <strong>${centsToDollars(info.allocatedCents)}</strong></span>
								<span>Target: <strong>${centsToDollars(info.targetCents)}</strong></span>
							</div>
							{#if info.diffCents !== 0}
								<div class="flex items-center justify-between text-[11px] text-status-danger font-medium">
									<span>
										{info.diffCents > 0 ? 'Over' : 'Short'} by ${centsToDollars(Math.abs(info.diffCents))}
									</span>
									{#if info.rowCount > 0}
										<button
											type="button"
											onclick={() => rebalanceTransaction(info.tx.id)}
											class="underline font-semibold"
										>
											Auto-balance
										</button>
									{/if}
								</div>
							{/if}
						</div>
					{/each}
				</div>

				<!-- Split line items -->
				<div class="space-y-2.5">
					{#each rows as row, idx (row.key)}
						<div class="rounded-xl border border-border bg-subtle/40 p-3 grid grid-cols-1 sm:grid-cols-12 gap-2 items-end">
							<div class="sm:col-span-4">
								<label for={`split-desc-${idx}`} class="block text-[10px] font-semibold text-ink-secondary mb-1">
									Description / Note
								</label>
								<input
									id={`split-desc-${idx}`}
									type="text"
									bind:value={row.description}
									placeholder="Item description"
									class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs text-ink-primary"
								/>
							</div>

							<div class={transactions.length > 1 ? 'sm:col-span-3' : 'sm:col-span-4'}>
								<label for={`split-cat-${idx}`} class="block text-[10px] font-semibold text-ink-secondary mb-1">
									Category
								</label>
								<select
									id={`split-cat-${idx}`}
									bind:value={row.categoryId}
									required
									class="w-full rounded-lg border border-border bg-canvas px-2 py-1.5 text-xs text-ink-primary"
								>
									<option value="" disabled>Select category...</option>
									{#each categories as cat (cat.id)}
										<option value={cat.id}>{cat.groupName} — {cat.name}</option>
									{/each}
								</select>
							</div>

							{#if transactions.length > 1}
								<div class="sm:col-span-2">
									<label for={`split-tx-${idx}`} class="block text-[10px] font-semibold text-ink-secondary mb-1">
										Bank Charge
									</label>
									<select
										id={`split-tx-${idx}`}
										bind:value={row.transactionId}
										class="w-full rounded-lg border border-border bg-canvas px-2 py-1.5 text-xs text-ink-primary"
									>
										{#each transactions as tx (tx.id)}
											<option value={tx.id}>
												${Math.abs(tx.amount).toFixed(2)} ({tx.transactionDate})
											</option>
										{/each}
									</select>
								</div>
							{/if}

							<div class="sm:col-span-2">
								<label for={`split-amt-${idx}`} class="block text-[10px] font-semibold text-ink-secondary mb-1">
									Amount ($)
								</label>
								<input
									id={`split-amt-${idx}`}
									type="number"
									step="0.01"
									min="0.01"
									bind:value={row.amountStr}
									required
									class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs font-mono text-ink-primary"
								/>
							</div>

							<div class="sm:col-span-1 flex justify-end">
								<button
									type="button"
									aria-label="Remove split row"
									disabled={rows.length <= transactions.length}
									onclick={() => removeRow(row.key)}
									class="px-2 py-1.5 rounded-lg text-xs text-status-danger hover:bg-status-danger-bg/60 disabled:opacity-30"
								>
									✕
								</button>
							</div>
						</div>
					{/each}

					<div class="flex flex-wrap gap-2">
						{#each transactions as tx (tx.id)}
							<button
								type="button"
								onclick={() => addRow(tx.id)}
								class="px-2.5 py-1 rounded-lg border border-border bg-subtle hover:bg-surface-hover text-xs font-medium text-ink-secondary hover:text-ink-primary"
							>
								+ Add Split Row{transactions.length > 1 ? ` ($${Math.abs(tx.amount).toFixed(2)})` : ''}
							</button>
						{/each}
					</div>
				</div>
			{/if}

			<div class="flex items-center justify-end gap-2 border-t border-border pt-3">
				<button
					type="button"
					disabled={isSubmitting}
					onclick={() => (typeof dialogEl?.close === 'function' ? dialogEl.close() : onClose())}
					class="px-3.5 py-2 rounded-lg text-xs font-medium border border-border bg-subtle hover:bg-surface-hover text-ink-primary"
				>
					Cancel
				</button>
				<button
					type="submit"
					disabled={!canSubmit}
					data-testid="submit-apply-splits-btn"
					class="px-4 py-2 rounded-lg text-xs font-semibold bg-accent-primary text-accent-primary-text hover:opacity-90 disabled:opacity-40"
				>
					{isSubmitting ? 'Applying...' : 'Apply Splits'}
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

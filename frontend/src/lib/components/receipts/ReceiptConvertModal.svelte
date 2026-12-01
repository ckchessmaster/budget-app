<script lang="ts">
	import { onMount } from 'svelte';
	import {
		convertReceiptToManual,
		type ConvertReceiptResponse,
		type ReceiptDTO
	} from '$lib/api/receipts';
	import type { AccountItem } from '$lib/types/transaction';

	interface CategoryOption {
		id: string;
		name: string;
		groupName: string;
	}

	interface DraftSplit {
		key: string;
		description: string;
		amountStr: string; // positive in UI; negated when sent for expense creation
		categoryId: string;
	}

	interface Props {
		open: boolean;
		receipt: ReceiptDTO | null;
		accounts: AccountItem[];
		categories: CategoryOption[];
		onClose: () => void;
		onConverted: (res: ConvertReceiptResponse) => void;
	}

	let { open, receipt, accounts, categories, onClose, onConverted }: Props = $props();

	let dialogEl = $state<HTMLDialogElement | null>(null);
	let accountId = $state('');
	let merchantName = $state('');
	let transactionDate = $state('');
	let useSplits = $state(false);
	let singleCategoryId = $state('');
	let userNotes = $state('');
	let splits = $state<DraftSplit[]>([]);
	let isSubmitting = $state(false);
	let errorMsg = $state('');

	let eligibleAccounts = $derived.by(() => {
		const onBudget = accounts.filter((a) => a.isOnBudget);
		return onBudget.length > 0 ? onBudget : accounts;
	});

	function toCents(val: string | number | null | undefined): number {
		if (val == null || val === '') return 0;
		const n = typeof val === 'number' ? val : Number(val);
		if (!Number.isFinite(n)) return 0;
		return Math.round(n * 100);
	}

	function centsToDollars(cents: number): string {
		return (cents / 100).toFixed(2);
	}

	function allocateProportionalCents(baseCents: number[], totalTargetCents: number): number[] {
		if (baseCents.length === 0) return [];
		const baseSum = baseCents.reduce((acc, c) => acc + c, 0);
		if (baseSum <= 0 || totalTargetCents <= 0) return baseCents.map((c) => Math.max(0, c));
		const allocated = baseCents.map((c) => Math.floor((c * totalTargetCents) / baseSum));
		const rem = totalTargetCents - allocated.reduce((acc, c) => acc + c, 0);
		let maxIdx = 0;
		for (let i = 1; i < baseCents.length; i++) {
			if (baseCents[i] > baseCents[maxIdx]) maxIdx = i;
		}
		if (rem !== 0) allocated[maxIdx] = Math.max(0, allocated[maxIdx] + rem);
		return allocated;
	}

	function initForm(r: ReceiptDTO) {
		errorMsg = '';
		const cc = eligibleAccounts.find((a) => a.type === 'credit_card');
		accountId = cc?.id ?? eligibleAccounts[0]?.id ?? '';
		merchantName = r.merchant_name || 'Manual Receipt';
		transactionDate = r.receipt_date || new Date().toISOString().slice(0, 10);
		userNotes = r.order_id ? `Order #${r.order_id}` : '';

		const fallbackCat = categories[0]?.id ?? '';
		const totalCents = Math.max(0, toCents(r.total_amount));

		if (r.line_items.length >= 2) {
			useSplits = true;
			const alloc = allocateProportionalCents(
				r.line_items.map((it) => Math.max(0, toCents(it.amount))),
				totalCents
			);
			splits = r.line_items.map((it, idx) => ({
				key: it.id || `sp-${idx}`,
				description: it.description,
				amountStr: centsToDollars(alloc[idx]),
				categoryId: it.suggested_category_id || fallbackCat
			}));
			singleCategoryId = '';
		} else {
			useSplits = false;
			singleCategoryId = r.line_items[0]?.suggested_category_id || fallbackCat;
			splits = [
				{
					key: 'sp-0',
					description: r.line_items[0]?.description || merchantName,
					amountStr: centsToDollars(totalCents),
					categoryId: singleCategoryId
				}
			];
		}
	}

	let lastInitId = $state('');
	$effect(() => {
		if (!dialogEl) return;
		if (open && receipt) {
			if (receipt.id !== lastInitId) {
				lastInitId = receipt.id;
				initForm(receipt);
			}
			if (!dialogEl.open && typeof dialogEl.showModal === 'function') dialogEl.showModal();
			else if (!dialogEl.open) dialogEl.setAttribute('open', '');
		} else {
			lastInitId = '';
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

	let targetCents = $derived(Math.max(0, toCents(receipt?.total_amount)));
	let splitSumCents = $derived(splits.reduce((acc, s) => acc + toCents(s.amountStr), 0));
	let canSubmit = $derived.by(() => {
		if (!receipt || targetCents <= 0 || !accountId || isSubmitting) return false;
		if (!useSplits) return true;
		return (
			splits.length >= 2 &&
			splitSumCents === targetCents &&
			splits.every((s) => toCents(s.amountStr) > 0 && s.categoryId !== '')
		);
	});

	async function handleSubmit(e: SubmitEvent) {
		e.preventDefault();
		if (!receipt || !canSubmit) return;
		isSubmitting = true;
		errorMsg = '';
		try {
			const res = await convertReceiptToManual(receipt.id, {
				account_id: accountId,
				merchant_name: merchantName.trim() || undefined,
				transaction_date: transactionDate || undefined,
				user_notes: userNotes.trim() || undefined,
				category_id: !useSplits && singleCategoryId ? singleCategoryId : null,
				splits: useSplits
					? splits.map((s) => ({
							amount: centsToDollars(-toCents(s.amountStr)),
							category_id: s.categoryId,
							user_notes: s.description.trim()
						}))
					: undefined
			});
			onConverted(res);
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to convert receipt';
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
	aria-labelledby="receipt-convert-modal-title"
	closedby={isSubmitting ? 'none' : 'any'}
	data-testid="receipt-convert-modal"
	onclose={handleNativeClose}
	oncancel={handleCancel}
	class="m-auto w-[calc(100%-1.5rem)] max-w-xl rounded-2xl border border-border bg-surface p-0 text-ink-primary shadow-2xl max-h-[90dvh] overflow-y-auto"
>
	{#if open && receipt}
		<form onsubmit={handleSubmit} class="p-5 sm:p-6 space-y-4">
			<div class="flex items-start justify-between gap-3 border-b border-border pb-3">
				<div>
					<h1 id="receipt-convert-modal-title" class="text-base font-semibold text-ink-primary">
						Convert Receipt to Manual Transaction
					</h1>
					<p class="text-xs text-ink-secondary mt-0.5">
						Creates a posted manual expense of <strong class="font-mono text-ink-primary">-${centsToDollars(targetCents)}</strong> and links it to this receipt.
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

			{#if targetCents <= 0}
				<div class="rounded-xl border border-status-warn/40 bg-status-warn-bg px-3 py-2 text-xs text-status-warn">
					This receipt does not have a positive total amount yet. Edit the receipt first to set a total.
				</div>
			{/if}

			<div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
				<div>
					<label for="convert-account" class="block text-[11px] font-medium text-ink-secondary mb-1">Account</label>
					<select id="convert-account" bind:value={accountId} required class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs">
						{#each eligibleAccounts as acct (acct.id)}
							<option value={acct.id}>{acct.name} ({acct.type})</option>
						{/each}
					</select>
				</div>
				<div>
					<label for="convert-date" class="block text-[11px] font-medium text-ink-secondary mb-1">Transaction Date</label>
					<input id="convert-date" type="date" bind:value={transactionDate} required class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs" />
				</div>
			</div>

			<div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
				<div>
					<label for="convert-merchant" class="block text-[11px] font-medium text-ink-secondary mb-1">Merchant</label>
					<input id="convert-merchant" type="text" bind:value={merchantName} required class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs" />
				</div>
				<div>
					<label for="convert-notes" class="block text-[11px] font-medium text-ink-secondary mb-1">Notes</label>
					<input id="convert-notes" type="text" bind:value={userNotes} placeholder="Optional note" class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs" />
				</div>
			</div>

			{#if splits.length >= 2}
				<label class="flex items-center gap-2 text-xs text-ink-primary cursor-pointer">
					<input type="checkbox" bind:checked={useSplits} class="rounded border-border accent-accent-pop" />
					<span>Use itemized category splits from receipt ({splits.length} items)</span>
				</label>
			{/if}

			{#if !useSplits}
				<div>
					<label for="convert-category" class="block text-[11px] font-medium text-ink-secondary mb-1">Category</label>
					<select id="convert-category" bind:value={singleCategoryId} class="w-full rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs">
						<option value="">Uncategorized</option>
						{#each categories as cat (cat.id)}
							<option value={cat.id}>{cat.groupName} — {cat.name}</option>
						{/each}
					</select>
				</div>
			{:else}
				<div class="space-y-2 rounded-xl border border-border bg-subtle/40 p-3">
					<div class="flex items-center justify-between text-xs">
						<span class="font-semibold text-ink-secondary">Itemized Splits</span>
						<span class="font-mono {splitSumCents === targetCents ? 'text-status-good' : 'text-status-danger'}">
							${centsToDollars(splitSumCents)} / ${centsToDollars(targetCents)}
						</span>
					</div>
					{#each splits as sp, idx (sp.key)}
						<div class="grid grid-cols-12 gap-1.5 items-center">
							<input type="text" bind:value={sp.description} class="col-span-5 rounded-md border border-border bg-canvas px-2 py-1 text-xs" />
							<select bind:value={sp.categoryId} required class="col-span-4 rounded-md border border-border bg-canvas px-1.5 py-1 text-xs">
								<option value="" disabled>Category...</option>
								{#each categories as cat (cat.id)}
									<option value={cat.id}>{cat.groupName} — {cat.name}</option>
								{/each}
							</select>
							<input type="number" step="0.01" min="0.01" bind:value={sp.amountStr} required class="col-span-3 rounded-md border border-border bg-canvas px-2 py-1 text-xs font-mono" />
						</div>
					{/each}
				</div>
			{/if}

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
					disabled={!canSubmit}
					class="px-4 py-2 rounded-lg text-xs font-semibold bg-accent-primary text-accent-primary-text hover:opacity-90 disabled:opacity-40"
				>
					{isSubmitting ? 'Creating...' : 'Create Manual Transaction'}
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

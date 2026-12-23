<script lang="ts">
	import { createPrivacyCard } from '$lib/api/privacy';
	import CategorySearchPicker from '$lib/components/budget/CategorySearchPicker.svelte';
	import type { CategoryBudget } from '$lib/types/budget';
	import type {
		PrivacyCard,
		PrivacyCardType,
		PrivacySpendLimitDuration
	} from '$lib/types/privacy';

	interface Props {
		isOpen: boolean;
		categories: CategoryBudget[];
		prefillMemo?: string;
		prefillCategoryId?: string | null;
		prefillSpendLimitDollars?: number | null;
		onClose: () => void;
		onCreated?: (card: PrivacyCard) => Promise<void> | void;
	}

	let {
		isOpen,
		categories,
		prefillMemo = '',
		prefillCategoryId = null,
		prefillSpendLimitDollars = null,
		onClose,
		onCreated
	}: Props = $props();

	let cardType = $state<PrivacyCardType>('MERCHANT_LOCKED');
	let memo = $state('');
	let spendLimitDollars = $state('');
	let duration = $state<PrivacySpendLimitDuration>('MONTHLY');
	let categoryId = $state('');
	let syncEnvelopeLimit = $state(false);
	let autoPauseWhenDepleted = $state(false);
	let submitting = $state(false);
	let errorMsg = $state<string | null>(null);

	let wasOpen = false;
	$effect(() => {
		if (isOpen && !wasOpen) {
			errorMsg = null;
			cardType = 'MERCHANT_LOCKED';
			memo = prefillMemo ?? '';
			categoryId = prefillCategoryId ?? '';
			const ceiled =
				prefillSpendLimitDollars != null && Number.isFinite(prefillSpendLimitDollars)
					? Math.max(0, Math.ceil(prefillSpendLimitDollars))
					: null;
			spendLimitDollars = ceiled !== null ? String(ceiled) : '';
			duration = 'MONTHLY';
			syncEnvelopeLimit = Boolean(prefillCategoryId);
			autoPauseWhenDepleted = Boolean(prefillCategoryId);
		}
		wasOpen = isOpen;
	});

	$effect(() => {
		if (cardType === 'SINGLE_USE') {
			duration = 'TRANSACTION';
			syncEnvelopeLimit = false;
			autoPauseWhenDepleted = false;
		} else if (duration === 'TRANSACTION') {
			duration = 'MONTHLY';
		}
	});

	async function handleSubmit(e: SubmitEvent) {
		e.preventDefault();
		errorMsg = null;

		const trimmedMemo = memo.trim();
		if (!trimmedMemo) {
			errorMsg = 'Card memo is required.';
			return;
		}

		const rawLimit = String(spendLimitDollars ?? '').trim();
		const parsedDollars = rawLimit === '' ? 0 : Number(rawLimit);
		if (!Number.isFinite(parsedDollars) || parsedDollars < 0 || !Number.isInteger(parsedDollars)) {
			errorMsg = 'Spend limit must be a non-negative whole dollar amount.';
			return;
		}

		submitting = true;
		try {
			const card = await createPrivacyCard({
				type: cardType,
				memo: trimmedMemo,
				spend_limit_cents: parsedDollars * 100,
				spend_limit_duration: duration,
				category_id: categoryId || null,
				sync_envelope_limit: cardType === 'SINGLE_USE' ? false : syncEnvelopeLimit,
				auto_pause_when_depleted: cardType === 'SINGLE_USE' ? false : autoPauseWhenDepleted
			});
			await onCreated?.(card);
			onClose();
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to create Privacy.com card.';
		} finally {
			submitting = false;
		}
	}
</script>

{#if isOpen}
	<div
		class="fixed inset-0 z-50 flex justify-end bg-black/50 backdrop-blur-xs"
		role="dialog"
		aria-modal="true"
		aria-label="Create Privacy.com virtual card"
	>
		<button
			type="button"
			class="flex-1 cursor-default"
			aria-label="Close drawer"
			onclick={onClose}
		></button>
		<div
			class="flex h-full w-full max-w-md flex-col border-l border-border bg-surface shadow-2xl"
		>
			<div class="flex items-center justify-between border-b border-border px-5 py-4">
				<div>
					<h2 class="text-base font-semibold text-text-primary">New Privacy Card</h2>
					<p class="text-xs text-text-muted">Create a virtual card linked to your budget.</p>
				</div>
				<button
					type="button"
					onclick={onClose}
					class="rounded-md px-2 py-1 text-sm text-text-muted hover:bg-surface-hover hover:text-text-primary"
				>
					Close
				</button>
			</div>

			<form onsubmit={handleSubmit} class="flex flex-1 flex-col gap-4 overflow-y-auto p-5">
				{#if errorMsg}
					<div class="rounded-lg border border-red-500/30 bg-red-500/10 px-3 py-2 text-xs text-red-400">
						{errorMsg}
					</div>
				{/if}

				<label class="flex flex-col gap-1.5 text-xs font-medium text-text-secondary">
					Card Type
					<select
						bind:value={cardType}
						class="rounded-lg border border-border bg-surface-subtle px-3 py-2 text-sm text-text-primary"
					>
						<option value="MERCHANT_LOCKED">Merchant Locked</option>
						<option value="SINGLE_USE">Single Use</option>
						<option value="DIGITAL_WALLET">Digital Wallet (Privacy Everywhere)</option>
					</select>
				</label>

				<label class="flex flex-col gap-1.5 text-xs font-medium text-text-secondary">
					Memo
					<input
						type="text"
						bind:value={memo}
						placeholder="e.g. Groceries"
						required
						class="rounded-lg border border-border bg-surface-subtle px-3 py-2 text-sm text-text-primary"
					/>
				</label>

				<div class="grid grid-cols-2 gap-3">
					<label class="flex flex-col gap-1.5 text-xs font-medium text-text-secondary">
						Spend Limit ($)
						<input
							type="number"
							min="0"
							step="1"
							bind:value={spendLimitDollars}
							placeholder="0"
							class="rounded-lg border border-border bg-surface-subtle px-3 py-2 text-sm text-text-primary"
						/>
					</label>

					<label class="flex flex-col gap-1.5 text-xs font-medium text-text-secondary">
						Duration
						<select
							bind:value={duration}
							disabled={cardType === 'SINGLE_USE'}
							class="rounded-lg border border-border bg-surface-subtle px-3 py-2 text-sm text-text-primary disabled:opacity-60"
						>
							{#if cardType === 'SINGLE_USE'}
								<option value="TRANSACTION">Per Transaction</option>
							{:else}
								<option value="MONTHLY">Monthly</option>
								<option value="FOREVER">Total / Forever</option>
								<option value="ANNUALLY">Annually</option>
								<option value="TRANSACTION">Per Transaction</option>
							{/if}
						</select>
					</label>
				</div>

				<p class="text-[11px] leading-relaxed text-text-muted">
					Privacy.com spend limits require whole dollars (cents are rounded up).
					{#if duration === 'MONTHLY'}
						Note: Privacy.com enforces monthly limits on a trailing 30-day window.
					{/if}
				</p>

				<div class="flex flex-col gap-1.5 text-xs font-medium text-text-secondary">
					<span>Budget Category</span>
					<CategorySearchPicker
						id="privacy-card-category"
						{categories}
						bind:value={categoryId}
						ariaLabel="Budget Category"
						emptyOptionLabel="Unassigned (use rules / Catch Up)"
						placeholder="Search categories..."
						collapsible={true}
						testIdPrefix="privacy-card-category"
					/>
				</div>

				{#if cardType !== 'SINGLE_USE'}
					<div class="space-y-2.5 rounded-lg border border-border bg-surface-subtle/50 p-3">
						<label class="flex items-start gap-2.5 text-xs text-text-primary">
							<input
								type="checkbox"
								bind:checked={syncEnvelopeLimit}
								disabled={!categoryId}
								class="mt-0.5 rounded border-border"
							/>
							<span>
								<span class="font-medium">Sync envelope limit</span>
								<span class="block text-[11px] text-text-muted">
									Keep spend limit rounded up to the nearest whole dollar of the current month's Remaining balance.
								</span>
							</span>
						</label>

						<label class="flex items-start gap-2.5 text-xs text-text-primary">
							<input
								type="checkbox"
								bind:checked={autoPauseWhenDepleted}
								disabled={!categoryId}
								class="mt-0.5 rounded border-border"
							/>
							<span>
								<span class="font-medium">Auto-pause when depleted</span>
								<span class="block text-[11px] text-text-muted">
									Pause at $0 Remaining and auto-resume when re-funded. Never overrides manual pauses.
								</span>
							</span>
						</label>
					</div>
				{/if}

				<div class="mt-auto flex items-center justify-end gap-2 border-t border-border pt-4">
					<button
						type="button"
						onclick={onClose}
						class="rounded-lg border border-border px-3.5 py-2 text-xs font-medium text-text-secondary hover:bg-surface-hover"
					>
						Cancel
					</button>
					<button
						type="submit"
						disabled={submitting}
						class="rounded-lg bg-accent px-4 py-2 text-xs font-semibold text-white hover:opacity-90 disabled:opacity-60"
					>
						{submitting ? 'Creating...' : 'Create Card'}
					</button>
				</div>
			</form>
		</div>
	</div>
{/if}

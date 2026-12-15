<script lang="ts">
	import {
		createManualBalanceItem,
		deleteManualBalanceItem,
		updateManualBalanceItem
	} from '$lib/api/insights';
	import type {
		AvailableLoanOption,
		ManualAssetRow,
		ManualBalanceCategory,
		ManualLiabilityRow
	} from '$lib/types/insights';

	export type EditableManualItem =
		| { kind: 'asset'; item: ManualAssetRow }
		| { kind: 'liability'; item: ManualLiabilityRow };

	interface Props {
		isOpen: boolean;
		editing: EditableManualItem | null;
		availableLoans: AvailableLoanOption[];
		onClose: () => void;
		onSaved: () => Promise<void> | void;
	}

	let { isOpen, editing, availableLoans, onClose, onSaved }: Props = $props();

	const CATEGORIES: { value: ManualBalanceCategory; label: string; isAsset: boolean }[] = [
		{ value: 'REAL_ESTATE', label: 'Real Estate', isAsset: true },
		{ value: 'VEHICLE', label: 'Vehicle', isAsset: true },
		{ value: 'OTHER_ASSET', label: 'Other Asset', isAsset: true },
		{ value: 'OTHER_LIABILITY', label: 'Other Liability', isAsset: false }
	];

	let name = $state('');
	let category = $state<ManualBalanceCategory>('REAL_ESTATE');
	let currentValueStr = $state('');
	let linkedLoanId = $state('');
	let confirmDelete = $state(false);
	let isSaving = $state(false);
	let errorMsg = $state('');

	$effect(() => {
		if (isOpen) {
			confirmDelete = false;
			errorMsg = '';
			if (editing) {
				name = editing.item.name;
				category = editing.item.category;
				currentValueStr = editing.item.currentValue.toFixed(2);
				linkedLoanId =
					editing.kind === 'asset' && editing.item.linkedLoan
						? editing.item.linkedLoan.accountId
						: '';
			} else {
				name = '';
				category = 'REAL_ESTATE';
				currentValueStr = '';
				linkedLoanId = '';
			}
		}
	});

	let isAssetCategory = $derived(category !== 'OTHER_LIABILITY');

	$effect(() => {
		if (!isAssetCategory && linkedLoanId !== '') {
			linkedLoanId = '';
		}
	});

	let parsedValue = $derived.by(() => {
		const n = Number(currentValueStr);
		return Number.isFinite(n) && n >= 0 ? n : null;
	});

	let selectedLoan = $derived(
		availableLoans.find((l) => l.accountId === linkedLoanId) ?? null
	);

	let previewNetEquity = $derived.by(() => {
		if (!isAssetCategory || parsedValue === null || !selectedLoan) return null;
		return parsedValue - selectedLoan.debtAmount;
	});

	function fmtMoney(n: number): string {
		const abs = Math.abs(n).toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		});
		return n < -0.005 ? `-$${abs}` : `$${abs}`;
	}

	function handleKeydown(e: KeyboardEvent) {
		if (isOpen && e.key === 'Escape' && !isSaving) {
			e.preventDefault();
			onClose();
		}
	}

	async function handleSubmit(e: Event) {
		e.preventDefault();
		const trimmedName = name.trim();
		if (!trimmedName) {
			errorMsg = 'Please enter a name for this balance sheet item.';
			return;
		}
		if (parsedValue === null) {
			errorMsg = 'Please enter a valid non-negative dollar amount.';
			return;
		}

		isSaving = true;
		errorMsg = '';
		try {
			if (editing) {
				const hadLink = editing.kind === 'asset' && editing.item.linkedLoan !== null;
				const nextLink = isAssetCategory && linkedLoanId ? linkedLoanId : null;
				await updateManualBalanceItem(editing.item.id, {
					name: trimmedName,
					category,
					currentValue: parsedValue,
					linkedLoanAccountId: nextLink ?? undefined,
					clearLinkedLoan: hadLink && nextLink === null,
					confirmValuation: true
				});
			} else {
				await createManualBalanceItem({
					name: trimmedName,
					category,
					currentValue: parsedValue,
					linkedLoanAccountId: isAssetCategory && linkedLoanId ? linkedLoanId : null
				});
			}
			await onSaved();
			onClose();
		} catch (err: any) {
			errorMsg = err?.message || 'Failed to save manual balance sheet item.';
		} finally {
			isSaving = false;
		}
	}

	async function handleDelete() {
		if (!editing) return;
		isSaving = true;
		errorMsg = '';
		try {
			await deleteManualBalanceItem(editing.item.id);
			await onSaved();
			onClose();
		} catch (err: any) {
			errorMsg = err?.message || 'Failed to delete manual item.';
		} finally {
			isSaving = false;
		}
	}
</script>

<svelte:window onkeydown={handleKeydown} />

{#if isOpen}
	<div class="fixed inset-0 z-50 flex items-center justify-center p-4">
		<button
			type="button"
			tabindex="-1"
			aria-label="Close manual balance item modal"
			onclick={() => {
				if (!isSaving) onClose();
			}}
			class="fixed inset-0 bg-black/50 backdrop-blur-xs"
		></button>

		<div
			role="dialog"
			aria-modal="true"
			aria-labelledby="manual-item-modal-title"
			data-testid="manual-balance-item-modal"
			class="relative z-10 w-full max-w-md rounded-2xl border border-border bg-surface text-ink-primary p-6 shadow-2xl flex flex-col gap-4"
		>
			<div class="flex items-start justify-between gap-3 border-b border-border pb-3">
				<div>
					<h2 id="manual-item-modal-title" class="text-base font-semibold text-ink-primary">
						{editing ? 'Edit Balance Sheet Item' : 'Add Asset or Liability'}
					</h2>
					<p class="text-xs text-ink-secondary mt-0.5">
						Track property, vehicles, or manual debts as simple fixed dollar values.
					</p>
				</div>
				<button
					type="button"
					aria-label="Close"
					onclick={() => {
						if (!isSaving) onClose();
					}}
					class="rounded-lg p-1 text-ink-muted hover:text-ink-primary hover:bg-surface-hover transition-colors"
				>
					✕
				</button>
			</div>

			<form onsubmit={handleSubmit} class="space-y-4">
				<div class="space-y-1.5">
					<label for="manual-item-name" class="block text-xs font-medium text-ink-secondary">
						Name
					</label>
					<input
						id="manual-item-name"
						data-testid="manual-item-name-input"
						type="text"
						bind:value={name}
						maxlength="150"
						placeholder="e.g., Primary Home, Family Vehicle"
						required
						class="w-full rounded-lg border border-border bg-canvas px-3 py-2 text-xs text-ink-primary focus:outline-none focus:ring-2 focus:ring-accent-pop"
					/>
				</div>

				<div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
					<div class="space-y-1.5">
						<label for="manual-item-category" class="block text-xs font-medium text-ink-secondary">
							Category
						</label>
						<select
							id="manual-item-category"
							data-testid="manual-item-category-select"
							bind:value={category}
							class="w-full rounded-lg border border-border bg-canvas px-3 py-2 text-xs text-ink-primary focus:outline-none focus:ring-2 focus:ring-accent-pop"
						>
							{#each CATEGORIES as cat (cat.value)}
								<option value={cat.value}>{cat.label}</option>
							{/each}
						</select>
					</div>

					<div class="space-y-1.5">
						<label for="manual-item-value" class="block text-xs font-medium text-ink-secondary">
							{isAssetCategory ? 'Current Dollar Value' : 'Amount Owed ($)'}
						</label>
						<input
							id="manual-item-value"
							data-testid="manual-item-value-input"
							type="number"
							step="0.01"
							min="0"
							bind:value={currentValueStr}
							placeholder="0.00"
							required
							class="w-full rounded-lg border border-border bg-canvas px-3 py-2 text-xs text-ink-primary tabular-nums focus:outline-none focus:ring-2 focus:ring-accent-pop"
						/>
					</div>
				</div>

				{#if isAssetCategory}
					<div class="space-y-1.5">
						<label for="manual-item-loan" class="block text-xs font-medium text-ink-secondary">
							Linked Loan Account <span class="text-ink-muted font-normal">(optional)</span>
						</label>
						<select
							id="manual-item-loan"
							data-testid="manual-item-loan-select"
							bind:value={linkedLoanId}
							class="w-full rounded-lg border border-border bg-canvas px-3 py-2 text-xs text-ink-primary focus:outline-none focus:ring-2 focus:ring-accent-pop"
						>
							<option value="">No linked loan</option>
							{#each availableLoans as loan (loan.accountId)}
								{@const linkedElsewhere =
									loan.linkedItemId !== null && loan.linkedItemId !== editing?.item.id}
								<option value={loan.accountId} disabled={linkedElsewhere}>
									{loan.name} ({fmtMoney(loan.debtAmount)} owed){linkedElsewhere
										? ` — linked to ${loan.linkedItemName}`
										: ''}
								</option>
							{/each}
						</select>
					</div>

					{#if previewNetEquity !== null && selectedLoan}
						<div
							data-testid="manual-item-equity-preview"
							class="rounded-xl border border-border bg-subtle px-3.5 py-2.5 text-xs flex items-center justify-between gap-2"
						>
							<span class="text-ink-secondary">
								Projected Net Equity ({fmtMoney(parsedValue ?? 0)} − {fmtMoney(selectedLoan.debtAmount)})
							</span>
							<strong
								class="tabular-nums {previewNetEquity < -0.005
									? 'text-status-danger'
									: 'text-status-good'}"
							>
								{fmtMoney(previewNetEquity)}
							</strong>
						</div>
					{/if}
				{/if}

				{#if errorMsg}
					<p
						data-testid="manual-item-modal-error"
						class="text-xs text-status-danger bg-status-danger-bg border border-status-danger/30 rounded-lg px-3 py-2"
					>
						{errorMsg}
					</p>
				{/if}

				<div class="flex flex-wrap items-center justify-between gap-2 pt-2 border-t border-border">
					{#if editing}
						{#if confirmDelete}
							<div class="flex items-center gap-2">
								<button
									type="button"
									data-testid="confirm-delete-manual-item-btn"
									onclick={handleDelete}
									disabled={isSaving}
									class="rounded-lg bg-status-danger px-3 py-1.5 text-xs font-semibold text-white hover:opacity-90 disabled:opacity-50"
								>
									Confirm Delete
								</button>
								<button
									type="button"
									onclick={() => (confirmDelete = false)}
									disabled={isSaving}
									class="text-xs text-ink-muted hover:text-ink-primary"
								>
									Cancel
								</button>
							</div>
						{:else}
							<button
								type="button"
								data-testid="delete-manual-item-btn"
								onclick={() => (confirmDelete = true)}
								disabled={isSaving}
								class="rounded-lg border border-status-danger/30 bg-status-danger-bg px-3 py-1.5 text-xs font-semibold text-status-danger hover:opacity-90"
							>
								Delete
							</button>
						{/if}
					{:else}
						<span></span>
					{/if}

					<div class="flex items-center gap-2">
						<button
							type="button"
							onclick={onClose}
							disabled={isSaving}
							class="rounded-lg border border-border bg-subtle px-3.5 py-2 text-xs font-medium text-ink-secondary hover:bg-surface-hover hover:text-ink-primary transition-colors"
						>
							Cancel
						</button>
						<button
							type="submit"
							data-testid="save-manual-item-btn"
							disabled={isSaving}
							class="rounded-lg bg-accent-primary px-4 py-2 text-xs font-semibold text-accent-primary-text hover:opacity-90 disabled:opacity-50 transition-opacity"
						>
							{isSaving ? 'Saving...' : editing ? 'Save Changes' : 'Add Item'}
						</button>
					</div>
				</div>
			</form>
		</div>
	</div>
{/if}

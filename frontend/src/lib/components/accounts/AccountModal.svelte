<script lang="ts">
	import { onMount } from 'svelte';
	import { createAccount, deleteAccount, updateAccount } from '$lib/api/transactions';
	import CategorySearchPicker from '$lib/components/budget/CategorySearchPicker.svelte';
	import type {
		AccountItem,
		AccountType,
		CreateAccountPayload,
		UpdateAccountPayload
	} from '$lib/types/transaction';

	interface CategoryOption {
		id: string;
		name: string;
		groupName: string;
	}

	interface Props {
		open: boolean;
		editingAccount: AccountItem | null;
		categories: CategoryOption[];
		simplefinConnected?: boolean;
		plaidConfigured?: boolean;
		plaidEnabled?: boolean;
		plaidItemsCount?: number;
		plaidMaxItems?: number;
		isPlatformAdmin?: boolean;
		isDemoMode?: boolean;
		onOpenSimpleFIN?: () => void;
		onOpenPlaid?: () => void;
		onClose: () => void;
		onSaved: (message?: string) => void;
	}

	let {
		open,
		editingAccount,
		categories,
		simplefinConnected = false,
		plaidConfigured = false,
		plaidEnabled = false,
		plaidItemsCount = 0,
		plaidMaxItems = 0,
		isPlatformAdmin = false,
		isDemoMode = false,
		onOpenSimpleFIN,
		onOpenPlaid,
		onClose,
		onSaved
	}: Props = $props();

	let dialogEl = $state<HTMLDialogElement | null>(null);

	let name = $state('');
	let type = $state<AccountType>('checking');
	let balanceInput = $state('0.00');
	let isCreditOverpaid = $state(false);
	let recordBalanceAdjustment = $state(false);

	let cardMode = $state<'PAY_IN_FULL' | 'DEBT_PAYDOWN'>('PAY_IN_FULL');
	let aprInput = $state('');
	let statementDueDayInput = $state('');
	let debtPayoffCategoryId = $state('');
	let initialDebtBaselineInput = $state('');
	let simplefinBalanceOnly = $state(false);
	let autoEnrollEnabled = $state(false);

	let isSubmitting = $state(false);
	let errorMsg = $state<string | null>(null);
	let confirmDelete = $state(false);
	let confirmUnlink = $state(false);

	let isEditing = $derived(editingAccount !== null);
	let isPlaidLinked = $derived(
		editingAccount?.syncProvider === 'plaid' || Boolean(editingAccount?.plaidAccountId)
	);
	let isStripeLinked = $derived(
		editingAccount?.syncProvider === 'stripe' || Boolean(editingAccount?.stripeAccountId)
	);
	let isSimplefinLinked = $derived(
		!isPlaidLinked &&
			!isStripeLinked &&
			(editingAccount?.syncProvider === 'simplefin' ||
				Boolean(editingAccount?.externalAccountId) ||
				(editingAccount?.simplefinLinkedCount ?? 0) > 0 ||
				Boolean(editingAccount?.simplefinOrgKey))
	);
	let isLinked = $derived(isPlaidLinked || isStripeLinked || isSimplefinLinked);
	let syncProviderLabel = $derived(
		isPlaidLinked ? 'Plaid' : isStripeLinked ? 'Stripe' : isSimplefinLinked ? 'SimpleFIN' : 'Manual'
	);
	let plaidAvailable = $derived(plaidConfigured && plaidEnabled);
	let plaidLimitReached = $derived(plaidAvailable && plaidItemsCount >= plaidMaxItems);
	let plaidCanConnect = $derived(plaidAvailable && !plaidLimitReached);
	let isDebtAccount = $derived(type === 'credit_card' || type === 'loan');
	let isTrackingType = $derived(type === 'investment' || type === 'crypto' || type === 'loan');

	function round2(n: number): number {
		return Math.round((n + Number.EPSILON) * 100) / 100;
	}

	let computedBalance = $derived.by(() => {
		const raw = Number(balanceInput);
		const safe = Number.isFinite(raw) ? raw : 0;
		if (isDebtAccount) {
			const mag = Math.abs(safe);
			if (mag === 0) return 0;
			return round2(isCreditOverpaid ? mag : -mag);
		}
		return round2(safe);
	});

	let balanceDelta = $derived.by(() => {
		if (!editingAccount) return 0;
		return round2(computedBalance - editingAccount.currentBalance);
	});

	let hasBalanceChanged = $derived(
		isEditing && !isLinked && Math.abs(balanceDelta) >= 0.005
	);

	function fmtSigned(n: number): string {
		const abs = Math.abs(n).toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		});
		return n < 0 ? `-$${abs}` : `+$${abs}`;
	}

	function fmtMoney(n: number): string {
		const abs = Math.abs(n).toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		});
		return n < 0 ? `-$${abs}` : `$${abs}`;
	}

	function hydrateForm(acct: AccountItem | null) {
		errorMsg = null;
		confirmDelete = false;
		confirmUnlink = false;
		recordBalanceAdjustment = false;

		if (acct) {
			name = acct.name;
			type = acct.type;
			if (acct.type === 'credit_card' || acct.type === 'loan') {
				isCreditOverpaid = acct.currentBalance > 0;
				balanceInput = Math.abs(acct.currentBalance).toFixed(2);
			} else {
				isCreditOverpaid = false;
				balanceInput = acct.currentBalance.toFixed(2);
			}
			cardMode = acct.cardMode ?? 'PAY_IN_FULL';
			aprInput = acct.aprPercentage > 0 ? acct.aprPercentage.toString() : '';
			statementDueDayInput = acct.statementDueDay != null ? String(acct.statementDueDay) : '';
			debtPayoffCategoryId = acct.debtPayoffCategoryId ?? '';
			initialDebtBaselineInput =
				acct.initialDebtBaseline > 0 ? acct.initialDebtBaseline.toFixed(2) : '';
			simplefinBalanceOnly = Boolean(acct.simplefinBalanceOnly);
			autoEnrollEnabled = Boolean(acct.simplefinOrgKey);
		} else {
			name = '';
			type = 'checking';
			balanceInput = '0.00';
			isCreditOverpaid = false;
			cardMode = 'PAY_IN_FULL';
			aprInput = '';
			statementDueDayInput = '';
			debtPayoffCategoryId = '';
			initialDebtBaselineInput = '';
			simplefinBalanceOnly = false;
			autoEnrollEnabled = false;
		}
	}

	$effect(() => {
		if (!dialogEl) return;
		if (open) {
			hydrateForm(editingAccount);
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
			pressedOutside = el.open && isOutside(e);
		};
		const onUp = (e: PointerEvent) => {
			if (pressedOutside && el.open && isOutside(e)) {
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

	function handleNativeClose() {
		if (dialogEl) {
			dialogEl.returnValue = '';
		}
		confirmDelete = false;
		confirmUnlink = false;
		onClose();
	}

	function handleCancel(e: Event) {
		if (isSubmitting) {
			e.preventDefault();
		}
	}

	function handleTypeChange() {
		if (type !== 'credit_card' && type !== 'loan') {
			isCreditOverpaid = false;
		}
	}

	async function handleSubmit(e: SubmitEvent) {
		e.preventDefault();
		const trimmedName = name.trim();
		if (!trimmedName) {
			errorMsg = 'Account name is required.';
			return;
		}

		const parsedApr = String(aprInput ?? '').trim() === '' ? 0 : Number(aprInput);
		if (!Number.isFinite(parsedApr) || parsedApr < 0) {
			errorMsg = 'APR must be 0 or greater.';
			return;
		}

		let parsedDueDay: number | null = null;
		if (type === 'credit_card' && String(statementDueDayInput ?? '').trim() !== '') {
			const d = Number(statementDueDayInput);
			if (!Number.isInteger(d) || d < 1 || d > 31) {
				errorMsg = 'Statement due day must be a whole number between 1 and 31.';
				return;
			}
			parsedDueDay = d;
		}

		if (type === 'credit_card' && cardMode === 'DEBT_PAYDOWN' && !debtPayoffCategoryId) {
			errorMsg = 'Please select a Debt Payoff Category for Debt Paydown mode.';
			return;
		}

		const isLinkedDebt =
			(type === 'credit_card' && cardMode === 'DEBT_PAYDOWN') ||
			(type === 'loan' && Boolean(debtPayoffCategoryId));
		const hasExplicitBaseline = String(initialDebtBaselineInput ?? '').trim() !== '';
		const parsedBaseline = hasExplicitBaseline
			? Math.max(0, round2(Number(initialDebtBaselineInput) || 0))
			: !isEditing && isLinkedDebt
				? Math.abs(computedBalance)
				: 0;

		isSubmitting = true;
		errorMsg = null;

		try {
			if (!editingAccount) {
				const payload: CreateAccountPayload = {
					name: trimmedName,
					type,
					currentBalance: computedBalance,
					isOnBudget: !isTrackingType,
					cardMode: type === 'credit_card' ? cardMode : 'PAY_IN_FULL',
					aprPercentage: type === 'credit_card' || type === 'loan' ? round2(parsedApr) : 0,
					statementDueDay: type === 'credit_card' ? parsedDueDay : null,
					debtPayoffCategoryId: isLinkedDebt ? debtPayoffCategoryId : null,
					initialDebtBaseline: isLinkedDebt || (type === 'loan' && hasExplicitBaseline) ? parsedBaseline : 0
				};
				await createAccount(payload);
				onSaved(`Created account "${trimmedName}".`);
			} else {
				const payload: UpdateAccountPayload = {
					name: trimmedName,
					type,
					isOnBudget: !isTrackingType,
					aprPercentage: type === 'credit_card' || type === 'loan' ? round2(parsedApr) : 0
				};

				if (!isLinked) {
					payload.currentBalance = computedBalance;
					if (hasBalanceChanged && recordBalanceAdjustment) {
						payload.recordBalanceAdjustment = true;
					}
				}
				if (isSimplefinLinked) {
					payload.simplefinBalanceOnly = simplefinBalanceOnly;
					if (editingAccount.simplefinOrgKey && !autoEnrollEnabled) {
						payload.clearSimplefinOrgKey = true;
					}
				}

				if (type === 'credit_card') {
					payload.cardMode = cardMode;
					if (parsedDueDay !== null) {
						payload.statementDueDay = parsedDueDay;
					} else if (editingAccount.statementDueDay !== null) {
						payload.clearStatementDueDay = true;
					}

					if (cardMode === 'DEBT_PAYDOWN') {
						payload.debtPayoffCategoryId = debtPayoffCategoryId;
						payload.initialDebtBaseline = parsedBaseline;
					} else {
						if (editingAccount.debtPayoffCategoryId !== null) {
							payload.clearDebtPayoffCategory = true;
						}
						payload.initialDebtBaseline = 0;
					}
				} else {
					payload.cardMode = 'PAY_IN_FULL';
					if (editingAccount.statementDueDay !== null) {
						payload.clearStatementDueDay = true;
					}
					if (type === 'loan') {
						if (debtPayoffCategoryId) {
							payload.debtPayoffCategoryId = debtPayoffCategoryId;
							payload.initialDebtBaseline = hasExplicitBaseline
								? parsedBaseline
								: editingAccount.initialDebtBaseline > 0
									? editingAccount.initialDebtBaseline
									: Math.abs(computedBalance);
						} else {
							if (editingAccount.debtPayoffCategoryId !== null) {
								payload.clearDebtPayoffCategory = true;
							}
							payload.initialDebtBaseline = hasExplicitBaseline ? parsedBaseline : 0;
						}
					} else {
						if (editingAccount.debtPayoffCategoryId !== null) {
							payload.clearDebtPayoffCategory = true;
						}
						payload.initialDebtBaseline = 0;
					}
				}

				await updateAccount(editingAccount.id, payload);
				onSaved(`Updated account "${trimmedName}".`);
			}
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to save account.';
		} finally {
			isSubmitting = false;
		}
	}

	async function handleDeleteConfirmed() {
		if (!editingAccount) return;
		isSubmitting = true;
		errorMsg = null;
		try {
			const deletedName = editingAccount.name;
			await deleteAccount(editingAccount.id);
			onSaved(`Deleted account "${deletedName}".`);
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to delete account.';
		} finally {
			isSubmitting = false;
		}
	}

	async function handleUnlinkConfirmed() {
		if (!editingAccount) return;
		isSubmitting = true;
		errorMsg = null;
		try {
			const acctName = editingAccount.name;
			const provider = isPlaidLinked ? 'Plaid' : 'SimpleFIN';
			await updateAccount(editingAccount.id, { unlinkExternal: true });
			onSaved(`Unlinked "${acctName}" from ${provider}. It is now manually tracked.`);
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to unlink account.';
		} finally {
			isSubmitting = false;
		}
	}
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<dialog
	bind:this={dialogEl}
	aria-labelledby="account-modal-title"
	closedby="any"
	onclose={handleNativeClose}
	oncancel={handleCancel}
	class="m-auto w-full max-w-lg rounded-2xl border border-border bg-surface p-0 text-ink-primary shadow-2xl max-h-[90dvh] overflow-y-auto"
>
	<div class="p-6">
		<div class="flex items-center justify-between border-b border-border pb-3">
			<div class="flex items-center gap-2">
				<h2 id="account-modal-title" class="text-base font-semibold text-ink-primary">
					{isEditing ? 'Edit Account' : 'Add Manual Account'}
				</h2>
				{#if isEditing}
					<span
						data-testid="account-modal-provider-badge"
						class="text-[11px] font-medium px-2 py-0.5 rounded-full border {isLinked
							? 'bg-accent-tint text-accent-pop border-accent-pop/30'
							: 'bg-subtle text-ink-secondary border-border'}"
					>
						{syncProviderLabel}
					</span>
				{/if}
			</div>
			<button
				type="button"
				aria-label="Close account modal"
				onclick={() => dialogEl?.close()}
				class="rounded-lg p-1 text-ink-muted hover:bg-surface-hover hover:text-ink-primary transition-colors"
			>
				✕
			</button>
		</div>

		{#if !isEditing && !isDemoMode && (onOpenSimpleFIN || onOpenPlaid)}
			<div
				data-testid="account-modal-simplefin-callout"
				class="mt-4 rounded-xl border border-accent-pop/30 bg-accent-tint/50 px-3.5 py-2.5 space-y-2.5"
			>
				<div class="flex flex-wrap items-center justify-between gap-2.5">
					<div class="min-w-0 flex-1">
						<p class="text-xs font-semibold text-ink-primary">
							{#if onOpenPlaid && plaidAvailable}
								Want automatic bank or Venmo sync?
							{:else if simplefinConnected}
								Adding a bank account from SimpleFIN?
							{:else}
								Want automatic bank sync?
							{/if}
						</p>
						<p class="text-[11px] text-ink-secondary">
							{#if onOpenPlaid && plaidAvailable}
								Connect a bank or Venmo via Plaid ({plaidItemsCount}/{plaidMaxItems} seats used), or import accounts via SimpleFIN.
							{:else if simplefinConnected}
								Fetch newly linked accounts from your existing SimpleFIN connection.
							{:else}
								Connect SimpleFIN Bridge{onOpenPlaid ? ' or Plaid' : ''} to import accounts automatically.
							{/if}
						</p>
					</div>
					<div class="flex flex-wrap items-center gap-1.5 shrink-0">
						{#if onOpenPlaid}
							<button
								type="button"
								data-testid="switch-to-plaid-btn"
								disabled={!plaidCanConnect}
								title={!plaidConfigured
									? 'Plaid is not configured yet — contact your platform administrator.'
									: !plaidEnabled
										? 'Plaid is disabled for this workspace — contact your platform administrator to enable it.'
										: plaidLimitReached
											? 'All Plaid seats are in use — contact your platform administrator to add more seats.'
											: 'Connect a bank or Venmo via Plaid'}
								onclick={() => {
									dialogEl?.close();
									onOpenPlaid();
								}}
								class="rounded-lg bg-accent-primary px-3 py-1.5 text-xs font-semibold text-accent-primary-text hover:opacity-90 disabled:opacity-50 disabled:cursor-not-allowed transition-opacity"
							>
								{plaidAvailable ? `Connect Plaid (${plaidItemsCount}/${plaidMaxItems})` : 'Connect Plaid'}
							</button>
						{/if}
						{#if onOpenSimpleFIN}
							<button
								type="button"
								data-testid="switch-to-simplefin-btn"
								onclick={() => {
									dialogEl?.close();
									onOpenSimpleFIN();
								}}
								class="rounded-lg px-3 py-1.5 text-xs font-semibold transition-opacity {onOpenPlaid && plaidCanConnect
									? 'border border-border bg-surface text-ink-primary hover:bg-surface-hover'
									: 'bg-accent-primary text-accent-primary-text hover:opacity-90'}"
							>
								{simplefinConnected ? 'Fetch from SimpleFIN' : 'Connect SimpleFIN'}
							</button>
						{/if}
					</div>
				</div>
				{#if onOpenPlaid && (!plaidConfigured || !plaidEnabled || plaidLimitReached)}
					<p
						data-testid="account-modal-plaid-admin-hint"
						class="text-[11px] text-ink-secondary border-t border-accent-pop/20 pt-2"
					>
						{#if !plaidConfigured}
							Plaid is not configured yet. Contact your platform administrator to enable Plaid.
						{:else if !plaidEnabled}
							Plaid is disabled for this workspace. Contact your platform administrator to enable Plaid and add seats.
						{:else}
							All Plaid seats are in use ({plaidItemsCount}/{plaidMaxItems}). Contact your platform administrator to add more seats.
						{/if}
						{#if isPlatformAdmin}
							<a href="/admin" class="underline text-accent-pop ml-1">Open /admin &rarr;</a>
						{/if}
					</p>
				{/if}
			</div>
		{/if}

		<form onsubmit={handleSubmit} class="mt-4 space-y-4">
			<div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
				<div>
					<label for="acct-name" class="block text-xs font-medium text-ink-secondary mb-1">
						Account Name
					</label>
					<!-- svelte-ignore a11y_autofocus -->
					<input
						id="acct-name"
						type="text"
						bind:value={name}
						placeholder="e.g. Wallet Cash"
						autofocus
						required
						class="w-full rounded-lg border border-border bg-canvas px-3 py-2 text-sm text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
					/>
				</div>

				<div>
					<label for="acct-type" class="block text-xs font-medium text-ink-secondary mb-1">
						Account Type
					</label>
					<select
						id="acct-type"
						bind:value={type}
						onchange={handleTypeChange}
						class="w-full rounded-lg border border-border bg-canvas px-3 py-2 text-sm text-ink-primary focus:border-accent-pop focus:outline-none"
					>
						<option value="checking">Checking</option>
						<option value="savings">Savings</option>
						<option value="cash">Cash</option>
						<option value="credit_card">Credit Card</option>
						<option value="investment">Investment</option>
						<option value="crypto">Crypto</option>
						<option value="loan">Loan</option>
					</select>
				</div>
			</div>

			{#if isTrackingType}
				<p
					data-testid="account-tracking-note"
					class="rounded-lg border border-border bg-subtle px-3 py-2 text-[11px] text-ink-secondary"
				>
					Tracked for balance and net worth — internal transactions stay out of your monthly budget review. Payments from checking or credit cards still count in your budget.
				</p>
			{/if}

			{#if isLinked && editingAccount}
				<div class="rounded-lg border border-border bg-subtle p-3.5 space-y-2.5">
					<div class="flex items-center justify-between">
						<div>
							<p class="text-xs font-medium text-ink-secondary">Current Balance</p>
							<p class="text-[11px] text-ink-muted">
								Synced automatically via {isPlaidLinked
									? editingAccount.plaidInstitutionName
										? `Plaid (${editingAccount.plaidInstitutionName})`
										: 'Plaid'
									: isStripeLinked
										? editingAccount.stripeInstitutionName
											? `Stripe (${editingAccount.stripeInstitutionName})`
											: 'Stripe'
										: (editingAccount.simplefinLinkedCount ?? 0) > 1
											? `SimpleFIN (${editingAccount.simplefinLinkedCount} wallets rolled up)`
											: 'SimpleFIN'}
							</p>
						</div>
						<span
							class="text-base font-mono font-semibold {editingAccount.currentBalance < 0
								? 'text-status-danger'
								: 'text-status-good'}"
						>
							{fmtMoney(editingAccount.currentBalance)}
						</span>
					</div>

					{#if isSimplefinLinked}
						<div class="pt-2 border-t border-border space-y-2">
							<label class="flex items-start gap-2 text-xs text-ink-secondary cursor-pointer">
								<input
									type="checkbox"
									bind:checked={simplefinBalanceOnly}
									data-testid="account-modal-balance-only"
									class="mt-0.5 rounded border-border bg-canvas accent-accent-pop"
								/>
								<span>
									<strong class="text-ink-primary">Balance-only (skip transactions)</strong>
									<span class="block text-[11px] text-ink-muted">
										Updates the total balance on each sync without importing wallet transactions.
									</span>
								</span>
							</label>
							{#if editingAccount.simplefinOrgKey}
								<label class="flex items-start gap-2 text-xs text-ink-secondary cursor-pointer">
									<input
										type="checkbox"
										bind:checked={autoEnrollEnabled}
										data-testid="account-modal-auto-enroll"
										class="mt-0.5 rounded border-border bg-canvas accent-accent-pop"
									/>
									<span>
										<strong class="text-ink-primary">Auto-enroll new wallets</strong>
										<span class="block text-[11px] text-ink-muted">
											Automatically roll in new SimpleFIN wallets from <span class="font-mono">{editingAccount.simplefinOrgKey}</span>.
										</span>
									</span>
								</label>
							{/if}
						</div>
					{/if}

					{#if !confirmUnlink}
						<div class="pt-1 border-t border-border flex justify-end">
							<button
								type="button"
								onclick={() => (confirmUnlink = true)}
								disabled={isSubmitting}
								class="text-xs text-status-warn hover:underline"
							>
								Unlink from {syncProviderLabel}
							</button>
						</div>
					{:else}
						<div class="pt-2 border-t border-border space-y-2">
							<p class="text-xs text-status-warn">
								Convert to a manual account? {syncProviderLabel} will stop syncing this account's balance and transactions.
							</p>
							<div class="flex justify-end gap-2">
								<button
									type="button"
									onclick={() => (confirmUnlink = false)}
									disabled={isSubmitting}
									class="rounded-md border border-border bg-subtle px-2.5 py-1 text-xs text-ink-secondary hover:bg-surface-hover hover:text-ink-primary transition-colors"
								>
									Cancel
								</button>
								<button
									type="button"
									onclick={handleUnlinkConfirmed}
									disabled={isSubmitting}
									class="rounded-md border border-status-warn/40 bg-status-warn-bg px-3 py-1 text-xs font-semibold text-status-warn hover:opacity-90 disabled:opacity-50 transition-opacity"
								>
									Confirm Unlink
								</button>
							</div>
						</div>
					{/if}
				</div>
			{:else}
				<div class="space-y-2.5">
					<div>
						<label for="acct-balance" class="block text-xs font-medium text-ink-secondary mb-1">
							{#if isDebtAccount}
								{isCreditOverpaid ? 'Credit Balance ($)' : 'Amount Owed ($)'}
							{:else}
								{isEditing ? 'Current Balance ($)' : 'Starting Balance ($)'}
							{/if}
						</label>
						<input
							id="acct-balance"
							type="number"
							step="0.01"
							min={isDebtAccount ? '0' : undefined}
							bind:value={balanceInput}
							required
							class="w-full rounded-lg border border-border bg-canvas px-3 py-2 text-sm font-mono text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
						/>
						{#if isDebtAccount}
							<div class="mt-2 flex items-center justify-between gap-2">
								<label for="acct-credit-overpaid" class="flex items-center gap-2 text-xs text-ink-secondary cursor-pointer">
									<input
										id="acct-credit-overpaid"
										type="checkbox"
										bind:checked={isCreditOverpaid}
										class="rounded border-border bg-canvas accent-accent-pop"
									/>
									<span>Account has a positive / credit balance (overpaid)</span>
								</label>
								<span class="text-[11px] font-mono text-ink-muted">
									Stored: {fmtMoney(computedBalance)}
								</span>
							</div>
						{/if}
					</div>

					{#if hasBalanceChanged}
						<label
							for="acct-record-adj"
							class="flex items-start gap-2.5 rounded-lg border border-accent-pop/30 bg-accent-tint p-3 cursor-pointer"
						>
							<input
								id="acct-record-adj"
								type="checkbox"
								bind:checked={recordBalanceAdjustment}
								class="mt-0.5 rounded border-border bg-canvas accent-accent-pop"
							/>
							<div>
								<span class="block text-xs font-medium text-accent-pop">
									Record balance adjustment transaction ({fmtSigned(balanceDelta)})
								</span>
								<span class="block text-[11px] text-ink-secondary">
									Adds an uncategorized "Balance Adjustment" entry to the transaction ledger.
								</span>
							</div>
						</label>
					{/if}
				</div>
			{/if}

			{#if type === 'credit_card'}
				<div class="rounded-lg border border-border bg-subtle p-3.5 space-y-3">
					<p class="text-xs font-semibold uppercase tracking-wider text-ink-secondary">
						Credit Card Settings
					</p>

					<div class="grid grid-cols-1 sm:grid-cols-3 gap-3">
						<div>
							<label for="acct-card-mode" class="block text-xs font-medium text-ink-secondary mb-1">
								Card Mode
							</label>
							<select
								id="acct-card-mode"
								bind:value={cardMode}
								class="w-full rounded-lg border border-border bg-canvas px-2.5 py-2 text-xs text-ink-primary focus:border-accent-pop focus:outline-none"
							>
								<option value="PAY_IN_FULL">Pay in Full</option>
								<option value="DEBT_PAYDOWN">Debt Paydown</option>
							</select>
						</div>

						<div>
							<label for="acct-apr" class="block text-xs font-medium text-ink-secondary mb-1">
								APR (%)
							</label>
							<input
								id="acct-apr"
								type="number"
								step="0.01"
								min="0"
								bind:value={aprInput}
								placeholder="0.00"
								class="w-full rounded-lg border border-border bg-canvas px-2.5 py-2 text-xs text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
							/>
						</div>

						<div>
							<label for="acct-due-day" class="block text-xs font-medium text-ink-secondary mb-1">
								Due Day (1–31)
							</label>
							<input
								id="acct-due-day"
								type="number"
								step="1"
								min="1"
								max="31"
								bind:value={statementDueDayInput}
								placeholder="Optional"
								class="w-full rounded-lg border border-border bg-canvas px-2.5 py-2 text-xs text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
							/>
						</div>
					</div>

					{#if cardMode === 'DEBT_PAYDOWN'}
						<div class="grid grid-cols-1 sm:grid-cols-2 gap-3 pt-1">
							<div>
								<label for="acct-debt-cat" class="block text-xs font-medium text-ink-secondary mb-1">
									Debt Payoff Category
								</label>
								<CategorySearchPicker
									id="acct-debt-cat"
									{categories}
									bind:value={debtPayoffCategoryId}
									ariaLabel="Debt Payoff Category"
									collapsible={true}
									testIdPrefix="acct-debt-cat"
								/>
								{#if categories.length === 0}
									<p class="text-[11px] text-status-warn mt-1">
										No categories found. Create one on the Budget page first.
									</p>
								{/if}
							</div>

							<div>
								<label for="acct-debt-baseline" class="block text-xs font-medium text-ink-secondary mb-1">
									Initial Debt Baseline ($)
								</label>
								<input
									id="acct-debt-baseline"
									type="number"
									step="0.01"
									min="0"
									bind:value={initialDebtBaselineInput}
									placeholder="Defaults to owed balance"
									class="w-full rounded-lg border border-border bg-canvas px-2.5 py-2 text-xs text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
								/>
							</div>
						</div>
					{/if}
				</div>
			{:else if type === 'loan'}
				<div class="rounded-lg border border-border bg-canvas/60 p-3.5 space-y-3">
					<p class="text-xs font-semibold text-ink-primary">Loan Settings</p>

					<div>
						<label for="acct-apr" class="block text-xs font-medium text-ink-secondary mb-1">
							APR (%)
						</label>
						<input
							id="acct-apr"
							type="number"
							step="0.01"
							min="0"
							bind:value={aprInput}
							placeholder="Optional (e.g. 5.99)"
							class="w-full rounded-lg border border-border bg-canvas px-3 py-2 text-sm text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
						/>
					</div>

					<div class="grid grid-cols-1 sm:grid-cols-2 gap-3 pt-1">
						<div>
							<div class="flex items-center justify-between gap-2 mb-1">
								<label for="acct-loan-debt-cat" class="block text-xs font-medium text-ink-secondary">
									Linked Budget Category
								</label>
								{#if debtPayoffCategoryId}
									<button
										type="button"
										onclick={() => (debtPayoffCategoryId = '')}
										class="text-[11px] font-medium text-ink-muted hover:text-ink-primary transition-colors"
									>
										Unlink
									</button>
								{/if}
							</div>
							<CategorySearchPicker
								id="acct-loan-debt-cat"
								{categories}
								bind:value={debtPayoffCategoryId}
								ariaLabel="Linked Budget Category"
								placeholder="Optional — link to a budget line item"
								collapsible={true}
								testIdPrefix="acct-loan-debt-cat"
							/>
							{#if categories.length === 0}
								<p class="text-[11px] text-status-warn mt-1">
									No categories found. Create one on the Budget page first.
								</p>
							{/if}
						</div>

						<div>
							<label for="acct-loan-debt-baseline" class="block text-xs font-medium text-ink-secondary mb-1">
								Initial Debt Baseline ($)
							</label>
							<input
								id="acct-loan-debt-baseline"
								type="number"
								step="0.01"
								min="0"
								bind:value={initialDebtBaselineInput}
								placeholder="Defaults to owed balance"
								class="w-full rounded-lg border border-border bg-canvas px-2.5 py-2 text-xs text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
							/>
						</div>
					</div>
				</div>
			{/if}

			{#if errorMsg}
				<p class="text-xs text-status-danger bg-status-danger-bg border border-status-danger/30 rounded-lg px-3 py-2">
					{errorMsg}
				</p>
			{/if}

			{#if isEditing && confirmDelete}
				<div class="rounded-lg border border-status-danger/40 bg-status-danger-bg p-3 space-y-2">
					<p class="text-xs text-status-danger">
						Delete "{editingAccount?.name}" and all of its transactions? This cannot be undone.
					</p>
					<div class="flex items-center justify-end gap-2">
						<button
							type="button"
							onclick={handleDeleteConfirmed}
							disabled={isSubmitting}
							class="rounded-lg bg-status-danger px-3 py-1.5 text-xs font-semibold text-accent-primary-text hover:opacity-90 disabled:opacity-50 transition-opacity"
						>
							Confirm Delete
						</button>
						<button
							type="button"
							onclick={() => (confirmDelete = false)}
							disabled={isSubmitting}
							class="rounded-lg border border-border bg-subtle px-3 py-1.5 text-xs font-medium text-ink-secondary hover:bg-surface-hover hover:text-ink-primary transition-colors"
						>
							Keep Account
						</button>
					</div>
				</div>
			{/if}

			<div class="flex items-center justify-between pt-2">
				{#if isEditing && !confirmDelete}
					<button
						type="button"
						onclick={() => (confirmDelete = true)}
						disabled={isSubmitting}
						class="rounded-lg border border-status-danger/40 px-3 py-2 text-xs font-medium text-status-danger hover:bg-status-danger-bg disabled:opacity-50 transition-colors"
					>
						Delete
					</button>
				{:else}
					<div></div>
				{/if}

				<div class="flex items-center gap-2">
					<button
						type="button"
						onclick={() => dialogEl?.close()}
						disabled={isSubmitting}
						class="rounded-lg border border-border bg-subtle px-3.5 py-2 text-xs font-medium text-ink-secondary hover:bg-surface-hover hover:text-ink-primary transition-colors"
					>
						Cancel
					</button>
					<button
						type="submit"
						disabled={isSubmitting}
						class="rounded-lg bg-accent-primary px-4 py-2 text-xs font-semibold text-accent-primary-text hover:opacity-90 disabled:opacity-50 transition-opacity"
					>
						{isSubmitting ? 'Saving...' : isEditing ? 'Save Changes' : 'Create Account'}
					</button>
				</div>
			</div>
		</form>
	</div>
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

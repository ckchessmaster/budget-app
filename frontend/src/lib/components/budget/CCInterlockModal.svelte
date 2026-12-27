<script lang="ts">
	import { onMount } from 'svelte';
	import { createCategory, resolveCCDebtInterlock } from '$lib/api/budget';
	import { updateAccount } from '$lib/api/transactions';
	import type { AccountItem } from '$lib/types/transaction';
	import type { CategoryBudget, CCDebtInterlock } from '$lib/types/budget';

	const NEW_CATEGORY_VALUE = '__new__';

	interface Props {
		isOpen: boolean;
		yearMonth: string; // YYYY-MM
		pendingInterlocks: CCDebtInterlock[];
		allMonthInterlocks: CCDebtInterlock[];
		accounts: AccountItem[];
		categories: CategoryBudget[];
		isOwner: boolean;
		readOnly?: boolean;
		onClose: () => void;
		onResolved: () => Promise<void> | void;
	}

	let {
		isOpen,
		yearMonth,
		pendingInterlocks,
		allMonthInterlocks,
		accounts,
		categories,
		isOwner,
		readOnly = false,
		onClose,
		onResolved
	}: Props = $props();

	let dialogEl = $state<HTMLDialogElement | null>(null);
	let activeTab = $state<'pending' | 'resolved'>('pending');
	let busyInterlockId = $state<string | null>(null);
	let errorMessage = $state<string | null>(null);

	// Convert-to-debt inline confirmation state
	let expandedId = $state<string | null>(null);
	let switchToDebtPaydown = $state(false);
	let selectedPayoffCategoryId = $state<string>('');
	let newCategoryName = $state('');
	let newCategoryBudget = $state('0');

	// Partial-failure recovery state (after CONVERT_TO_DEBT succeeded)
	let pendingModeSwitch = $state<{
		interlockId: string;
		accountId: string;
		accountName: string;
		createNew: boolean;
		categoryId: string | null;
		categoryName: string;
		monthlyBudget: number;
		error: string;
	} | null>(null);
	let retryingSwitch = $state(false);

	const resolvedInterlocks = $derived(
		allMonthInterlocks.filter((i) => i.status !== 'PENDING')
	);

	const isSubmitting = $derived(busyInterlockId !== null || retryingSwitch);

	// Tracks the isOpen value the last time this effect settled, so the UI-state reset
	// below runs only on the closed -> open transition. Without the guard, resolving an
	// interlock calls onResolved(), which reloads budget data and changes
	// pendingInterlocks while the modal is still open; re-running the reset then yanks the
	// user off the 'pending' tab (including after the last interlock is resolved, even when
	// a partial-failure recovery banner is on screen) and wipes expandedId, errorMessage,
	// and switchToDebtPaydown mid-flow.
	let wasOpen = false;

	$effect(() => {
		if (!dialogEl) return;
		if (isOpen) {
			if (!wasOpen) {
				activeTab = pendingInterlocks.length > 0 ? 'pending' : 'resolved';
				errorMessage = null;
				expandedId = null;
				switchToDebtPaydown = false;
			}
			if (!dialogEl.open) {
				dialogEl.showModal();
			}
			wasOpen = true;
		} else {
			if (dialogEl.open) {
				dialogEl.close();
			}
			wasOpen = false;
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

	function handleNativeClose() {
		if (dialogEl) dialogEl.returnValue = '';
		if (!isSubmitting) {
			onClose();
		}
	}

	function handleCancel(e: Event) {
		if (isSubmitting) {
			e.preventDefault();
		}
	}

	function fmt(n: number): string {
		return `$${Math.abs(n).toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		})}`;
	}

	function formatMonthLabel(ym: string): string {
		const slice = ym.slice(0, 7);
		const [y, m] = slice.split('-').map(Number);
		if (!y || !m) return slice;
		return new Date(Date.UTC(y, m - 1, 1)).toLocaleDateString('en-US', {
			month: 'short',
			year: 'numeric',
			timeZone: 'UTC'
		});
	}

	function formatDate(iso: string | null): string {
		if (!iso) return '—';
		const d = new Date(iso);
		if (Number.isNaN(d.getTime())) return iso.slice(0, 10);
		return d.toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' });
	}

	function getAccount(accountId: string | null): AccountItem | undefined {
		if (!accountId) return undefined;
		return accounts.find((a) => a.id === accountId);
	}

	function openConvertConfirm(interlock: CCDebtInterlock) {
		errorMessage = null;
		expandedId = interlock.id;
		switchToDebtPaydown = false;
		selectedPayoffCategoryId = categories[0]?.id ?? NEW_CATEGORY_VALUE;
		const name = interlock.accountName || getAccount(interlock.accountId)?.name || 'Card';
		newCategoryName = `${name} Payoff`;
		newCategoryBudget = '0';
	}

	function cancelConvertConfirm() {
		expandedId = null;
		switchToDebtPaydown = false;
		errorMessage = null;
	}

	async function handleKeepDeduction(interlock: CCDebtInterlock) {
		if (busyInterlockId || readOnly) return;
		errorMessage = null;
		busyInterlockId = interlock.id;
		try {
			await resolveCCDebtInterlock(interlock.id, 'KEEP_DEDUCTION');
			if (expandedId === interlock.id) expandedId = null;
			await onResolved();
		} catch (err) {
			errorMessage = err instanceof Error ? err.message : 'Failed to keep deduction';
		} finally {
			busyInterlockId = null;
		}
	}

	async function applyCardModeSwitch(params: {
		interlockId: string;
		accountId: string;
		accountName: string;
		createNew: boolean;
		categoryId: string | null;
		categoryName: string;
		monthlyBudget: number;
	}): Promise<boolean> {
		let targetCatId = params.categoryId;
		try {
			if (!targetCatId && params.createNew) {
				const trimmed = params.categoryName.trim();
				if (!trimmed) {
					throw new Error('Please enter a name for the new payoff category.');
				}
				const ymFull = yearMonth.length === 7 ? `${yearMonth}-01` : yearMonth;
				targetCatId = await createCategory({
					name: trimmed,
					group_name: 'Debt',
					monthly_budget: Number.isFinite(params.monthlyBudget) && params.monthlyBudget >= 0 ? params.monthlyBudget : 0,
					rollover_mode: 'ROLLOVER_BALANCE',
					target_cadence: 'MONTHLY',
					year_month: ymFull
				});
			}
			await updateAccount(params.accountId, {
				cardMode: 'DEBT_PAYDOWN',
				debtPayoffCategoryId: targetCatId
			});
			pendingModeSwitch = null;
			return true;
		} catch (err) {
			pendingModeSwitch = {
				...params,
				categoryId: targetCatId,
				error: err instanceof Error ? err.message : 'Failed to switch card to Debt Paydown mode.'
			};
			return false;
		}
	}

	async function handleConfirmConvertToDebt(interlock: CCDebtInterlock) {
		if (busyInterlockId || readOnly || !interlock.accountId) return;
		errorMessage = null;
		pendingModeSwitch = null;
		const account = getAccount(interlock.accountId);
		const shouldSwitch = isOwner && account?.cardMode === 'PAY_IN_FULL' && switchToDebtPaydown;
		const createNew = selectedPayoffCategoryId === NEW_CATEGORY_VALUE;
		const parsedBudget = Number(newCategoryBudget);

		if (shouldSwitch && createNew && !newCategoryName.trim()) {
			errorMessage = 'Please enter a name for the new payoff category.';
			return;
		}

		busyInterlockId = interlock.id;
		try {
			await resolveCCDebtInterlock(interlock.id, 'CONVERT_TO_DEBT');
			expandedId = null;

			if (shouldSwitch && interlock.accountId) {
				await applyCardModeSwitch({
					interlockId: interlock.id,
					accountId: interlock.accountId,
					accountName: interlock.accountName || account?.name || 'Credit Card',
					createNew,
					categoryId: createNew ? null : selectedPayoffCategoryId || null,
					categoryName: newCategoryName.trim(),
					monthlyBudget: Number.isFinite(parsedBudget) && parsedBudget >= 0 ? parsedBudget : 0
				});
			}

			await onResolved();
		} catch (err) {
			errorMessage = err instanceof Error ? err.message : 'Failed to convert deficit to debt';
		} finally {
			busyInterlockId = null;
		}
	}

	async function handleRetryModeSwitch() {
		if (!pendingModeSwitch || retryingSwitch) return;
		retryingSwitch = true;
		try {
			const ok = await applyCardModeSwitch(pendingModeSwitch);
			if (ok) {
				await onResolved();
			}
		} finally {
			retryingSwitch = false;
		}
	}
</script>

<dialog
	bind:this={dialogEl}
	aria-labelledby="cc-interlock-modal-title"
	closedby={isSubmitting ? 'none' : 'any'}
	onclose={handleNativeClose}
	oncancel={handleCancel}
	class="m-auto w-[min(94vw,42rem)] max-h-[90dvh] overflow-y-auto rounded-2xl border border-border bg-surface p-0 text-ink-primary shadow-2xl backdrop:bg-black/50"
>
	<div class="sticky top-0 z-10 flex items-center justify-between border-b border-border bg-surface px-5 py-4">
		<div>
			<h2 id="cc-interlock-modal-title" class="text-base font-semibold text-ink-primary">
				Credit Card Debt Interlocks
			</h2>
			<p class="text-xs text-ink-muted">{formatMonthLabel(yearMonth)}</p>
		</div>
		<button
			type="button"
			disabled={isSubmitting}
			onclick={() => dialogEl?.close()}
			aria-label="Close modal"
			class="cursor-pointer rounded-lg p-1.5 text-ink-muted transition-colors hover:bg-surface-hover hover:text-ink-primary disabled:opacity-50"
		>
			✕
		</button>
	</div>

	<div class="space-y-4 px-5 py-4">
		<div role="tablist" class="flex gap-1 rounded-xl border border-border bg-subtle p-1">
			<button
				type="button"
				role="tab"
				data-testid="cc-interlock-tab-pending"
				aria-selected={activeTab === 'pending'}
				onclick={() => (activeTab = 'pending')}
				class="flex-1 cursor-pointer rounded-lg px-3 py-1.5 text-xs font-semibold transition-colors {activeTab ===
				'pending'
					? 'bg-surface text-ink-primary shadow-sm'
					: 'text-ink-muted hover:text-ink-primary'}"
			>
				Pending ({pendingInterlocks.length})
			</button>
			<button
				type="button"
				role="tab"
				data-testid="cc-interlock-tab-resolved"
				aria-selected={activeTab === 'resolved'}
				onclick={() => (activeTab = 'resolved')}
				class="flex-1 cursor-pointer rounded-lg px-3 py-1.5 text-xs font-semibold transition-colors {activeTab ===
				'resolved'
					? 'bg-surface text-ink-primary shadow-sm'
					: 'text-ink-muted hover:text-ink-primary'}"
			>
				Resolved ({resolvedInterlocks.length})
			</button>
		</div>

		{#if errorMessage}
			<div
				data-testid="cc-interlock-error"
				role="alert"
				class="rounded-xl border border-status-danger/40 bg-status-danger-bg px-3 py-2 text-xs text-status-danger"
			>
				{errorMessage}
			</div>
		{/if}

		{#if pendingModeSwitch}
			<div
				data-testid="cc-interlock-partial-error"
				role="alert"
				class="space-y-2 rounded-xl border border-status-warn/40 bg-status-warn-bg px-3.5 py-3 text-xs text-ink-primary"
			>
				<p class="font-semibold text-status-warn">
					Deficit converted to debt, but switching {pendingModeSwitch.accountName} to Debt Paydown failed.
				</p>
				<p class="text-ink-secondary">{pendingModeSwitch.error}</p>
				<div class="flex flex-wrap items-center gap-2 pt-1">
					<button
						type="button"
						disabled={retryingSwitch}
						onclick={handleRetryModeSwitch}
						class="cursor-pointer rounded-lg border border-status-warn/40 bg-surface px-3 py-1.5 text-xs font-semibold text-status-warn hover:bg-surface-hover disabled:opacity-50"
					>
						{retryingSwitch ? 'Retrying...' : 'Retry Switch to Debt Paydown'}
					</button>
					<a href="/accounts" class="text-xs font-medium text-accent-primary underline">
						Open Accounts
					</a>
				</div>
			</div>
		{/if}

		{#if activeTab === 'pending'}
			{#if pendingInterlocks.length === 0}
				<p class="py-6 text-center text-sm text-ink-muted">
					No pending credit card debt interlocks for this month.
				</p>
			{:else}
				<div class="space-y-3">
					{#each pendingInterlocks as item (item.id)}
						{@const acct = getAccount(item.accountId)}
						{@const cardName = item.accountName || acct?.name || 'Unknown card'}
						{@const currentBaseline = acct?.initialDebtBaseline ?? 0}
						{@const nextBaseline = currentBaseline + item.deficitAmount}
						{@const isExpanded = expandedId === item.id}
						{@const isBusy = busyInterlockId === item.id}
						<article
							data-testid="cc-interlock-item-{item.id}"
							class="rounded-xl border border-border bg-subtle p-4"
						>
							<div class="flex flex-wrap items-start justify-between gap-2">
								<div class="space-y-1">
									<div class="flex flex-wrap items-center gap-2">
										<h3 class="text-sm font-semibold text-ink-primary">{cardName}</h3>
										{#if acct?.cardMode}
											<span
												class="rounded-full border border-border bg-surface px-2 py-0.5 text-[11px] font-medium text-ink-secondary"
											>
												{acct.cardMode === 'DEBT_PAYDOWN' ? 'Debt Paydown' : 'Pay in Full'}
											</span>
										{/if}
									</div>
									<p class="text-xs text-ink-muted">
										From {formatMonthLabel(item.sourceMonth)}
									</p>
								</div>
								<p class="text-base font-semibold tabular-nums text-status-warn">
									{fmt(item.deficitAmount)}
								</p>
							</div>

							{#if !readOnly}
								{#if isExpanded}
									<div
										data-testid="cc-interlock-convert-panel"
										class="mt-3 space-y-3 rounded-xl border border-border bg-surface p-3"
									>
										<div class="space-y-1 text-xs text-ink-secondary">
											<p>
												Adds <strong class="text-ink-primary">{fmt(item.deficitAmount)}</strong> to
												<strong class="text-ink-primary">{cardName}</strong> debt baseline
												({fmt(currentBaseline)} → {fmt(nextBaseline)}).
											</p>
											<p>
												Restores <strong class="text-status-good">+{fmt(item.deficitAmount)}</strong>
												to Left to Budget.
											</p>
										</div>

										{#if acct?.cardMode === 'PAY_IN_FULL'}
											{#if isOwner}
												<label class="flex cursor-pointer items-start gap-2 text-xs text-ink-primary">
													<input
														type="checkbox"
														bind:checked={switchToDebtPaydown}
														class="mt-0.5 rounded border-border"
													/>
													<span>Also switch this card to Debt Paydown mode</span>
												</label>

												{#if switchToDebtPaydown}
													<div class="space-y-2 rounded-lg border border-border bg-subtle p-2.5">
														<label class="block text-xs font-medium text-ink-secondary">
															Payoff Category
															<select
																bind:value={selectedPayoffCategoryId}
																class="mt-1 block w-full rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs text-ink-primary"
															>
																{#each categories as cat (cat.id)}
																	<option value={cat.id}>{cat.name}</option>
																{/each}
																<option value={NEW_CATEGORY_VALUE}>
																	+ Create new payoff category
																</option>
															</select>
														</label>

														{#if selectedPayoffCategoryId === NEW_CATEGORY_VALUE}
															<div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
																<label class="block text-xs text-ink-secondary">
																	Name
																	<input
																		type="text"
																		bind:value={newCategoryName}
																		class="mt-1 block w-full rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs text-ink-primary"
																	/>
																</label>
																<label class="block text-xs text-ink-secondary">
																	Monthly Budget
																	<input
																		type="number"
																		min="0"
																		step="0.01"
																		bind:value={newCategoryBudget}
																		class="mt-1 block w-full rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs text-ink-primary"
																	/>
																</label>
															</div>
														{/if}
													</div>
												{/if}
											{:else}
												<p class="text-[11px] text-ink-muted">
													Switching card mode to Debt Paydown requires a workspace Owner and can be done later in Accounts.
												</p>
											{/if}
										{/if}

										<div class="flex flex-wrap items-center justify-end gap-2 pt-1">
											<button
												type="button"
												disabled={isBusy}
												onclick={cancelConvertConfirm}
												class="cursor-pointer rounded-lg border border-border bg-subtle px-3 py-1.5 text-xs font-medium text-ink-primary hover:bg-surface-hover disabled:opacity-50"
											>
												Cancel
											</button>
											<button
												type="button"
												disabled={isBusy}
												onclick={() => handleConfirmConvertToDebt(item)}
												class="cursor-pointer rounded-lg bg-accent-primary px-3 py-1.5 text-xs font-semibold text-accent-primary-text hover:opacity-90 disabled:opacity-50"
											>
												{isBusy ? 'Converting...' : 'Confirm Convert to Debt'}
											</button>
										</div>
									</div>
								{:else}
									<div class="mt-3 flex flex-wrap items-center gap-2">
										<button
											type="button"
											disabled={isBusy}
											onclick={() => handleKeepDeduction(item)}
											class="cursor-pointer rounded-lg border border-border bg-surface px-3 py-1.5 text-xs font-semibold text-ink-primary hover:bg-surface-hover disabled:opacity-50"
										>
											{isBusy ? 'Saving...' : 'Keep Deduction'}
										</button>
										<button
											type="button"
											disabled={isBusy || !item.accountId}
											onclick={() => openConvertConfirm(item)}
											class="cursor-pointer rounded-lg bg-accent-primary px-3 py-1.5 text-xs font-semibold text-accent-primary-text hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-50"
										>
											Convert to Debt
										</button>
									</div>
								{/if}
							{/if}
						</article>
					{/each}
				</div>
			{/if}
		{:else if resolvedInterlocks.length === 0}
			<p class="py-6 text-center text-sm text-ink-muted">
				No resolved interlocks recorded for this month yet.
			</p>
		{:else}
			<div class="space-y-2.5">
				{#each resolvedInterlocks as item (item.id)}
					<article class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border bg-subtle px-4 py-3">
						<div class="space-y-0.5">
							<div class="flex flex-wrap items-center gap-2">
								<span class="text-sm font-semibold text-ink-primary">
									{item.accountName || 'Unknown card'}
								</span>
								<span
									class="rounded-full px-2 py-0.5 text-[11px] font-medium {item.status ===
									'RESOLVED_CONVERT_TO_DEBT'
										? 'bg-status-good-bg text-status-good'
										: 'bg-subtle text-ink-secondary'}"
								>
									{item.status === 'RESOLVED_CONVERT_TO_DEBT'
										? 'Converted to Debt'
										: 'Kept Deduction'}
								</span>
							</div>
							<p class="text-xs text-ink-muted">
								From {formatMonthLabel(item.sourceMonth)} · Resolved {formatDate(item.resolvedAt)}
							</p>
						</div>
						<span class="text-sm font-semibold tabular-nums text-ink-primary">
							{fmt(item.deficitAmount)}
						</span>
					</article>
				{/each}
			</div>
		{/if}
	</div>
</dialog>

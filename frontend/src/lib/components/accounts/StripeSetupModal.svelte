<script lang="ts">
	import { loadStripe } from '@stripe/stripe-js';
	import {
		completeStripeLink,
		createStripeSession,
		linkStripeAccounts,
		type LinkStripeAccountMapping,
		type StripeAccountView,
		type StripeCompleteAccountPayload
	} from '$lib/api/stripe';
	import type { AccountItem } from '$lib/types/transaction';

	interface SelectableStripeAccount {
		stripeAccountId: string;
		selected: boolean;
		budgetAccountId: string;
		name: string;
		type: AccountItem['type'];
		cardMode: 'PAY_IN_FULL' | 'DEBT_PAYDOWN';
		institutionName: string;
		last4: string | null;
		alreadyLinked: boolean;
	}

	interface Props {
		open: boolean;
		existingAccounts?: AccountItem[];
		relinkInstitutionName?: string | null;
		onClose: () => void;
		onLinked: (count: number, workflowId?: string) => void;
		onReconnected?: (workflowId?: string) => void;
	}

	let {
		open,
		existingAccounts = [],
		relinkInstitutionName = null,
		onClose,
		onLinked,
		onReconnected
	}: Props = $props();

	let dialogEl = $state<HTMLDialogElement | null>(null);
	let step = $state<'launch' | 'pick'>('launch');
	let busy = $state(false);
	let statusText = $state<string | null>(null);
	let errorMsg = $state<string | null>(null);
	let rows = $state<SelectableStripeAccount[]>([]);
	let launchedForOpen = $state(false);
	let cutoverOverride = $state('');

	let activeStripeAccountIds = $derived(
		new Set(
			rows
				.filter((r) => r.alreadyLinked && r.budgetAccountId)
				.map((r) => r.budgetAccountId)
		)
	);
	let unlinkedManualAccounts = $derived(
		existingAccounts.filter(
			(a) =>
				(!a.externalAccountId && !a.plaidAccountId && !a.stripeAccountId) ||
				activeStripeAccountIds.has(a.id)
		)
	);
	let otherFeedAccounts = $derived(
		existingAccounts.filter(
			(a) =>
				Boolean(a.externalAccountId || a.plaidAccountId || a.stripeAccountId) &&
				!activeStripeAccountIds.has(a.id)
		)
	);
	let selectedCount = $derived(rows.filter((r) => r.selected).length);
	let anyReplacingFeed = $derived(
		rows.some((r) => r.selected && isReplacingFeed(r.budgetAccountId))
	);

	function isReplacingFeed(budgetAccountId: string): boolean {
		if (!budgetAccountId) return false;
		const ex = existingAccounts.find((a) => a.id === budgetAccountId);
		if (!ex) return false;
		return Boolean(
			(ex.externalAccountId || ex.plaidAccountId || ex.stripeAccountId) &&
				!activeStripeAccountIds.has(ex.id)
		);
	}

	function handleBudgetAccountSelect(row: SelectableStripeAccount, newBudgetId: string) {
		row.budgetAccountId = newBudgetId;
		if (!newBudgetId) return;
		const ex = existingAccounts.find((a) => a.id === newBudgetId);
		if (ex) {
			row.name = ex.name;
			row.type = ex.type;
			row.cardMode = ex.cardMode;
		}
	}

	function buildPickerRows(accts: StripeAccountView[]): SelectableStripeAccount[] {
		return accts.map((sa) => {
			const linkedExisting = sa.budget_account_id
				? existingAccounts.find((a) => a.id === sa.budget_account_id)
				: undefined;
			const defaultName = sa.last4 ? `${sa.display_name} (${sa.last4})` : sa.display_name;
			return {
				stripeAccountId: sa.stripe_account_id,
				selected: true,
				budgetAccountId: sa.budget_account_id ?? '',
				name: linkedExisting?.name ?? defaultName,
				type: linkedExisting?.type ?? sa.suggested_type ?? 'checking',
				cardMode: linkedExisting?.cardMode ?? 'PAY_IN_FULL',
				institutionName: sa.institution_name,
				last4: sa.last4 ?? null,
				alreadyLinked: Boolean(sa.budget_account_id)
			};
		});
	}

	function resetState() {
		step = 'launch';
		busy = false;
		statusText = null;
		errorMsg = null;
		rows = [];
		launchedForOpen = false;
		cutoverOverride = '';
	}

	$effect(() => {
		if (!dialogEl) return;
		if (open && !dialogEl.open) {
			dialogEl.showModal();
		} else if (!open && dialogEl.open) {
			dialogEl.close();
		}
	});

	$effect(() => {
		if (!open) {
			resetState();
			return;
		}
		if (!launchedForOpen) {
			launchedForOpen = true;
			void startStripeFlow();
		}
	});

	async function startStripeFlow() {
		busy = true;
		errorMsg = null;
		statusText = relinkInstitutionName
			? `Opening Stripe re-authentication for ${relinkInstitutionName}…`
			: 'Creating Stripe Financial Connections session…';
		try {
			const session = await createStripeSession(relinkInstitutionName ?? undefined);
			const stripe = await loadStripe(session.publishable_key);
			if (!stripe) {
				throw new Error('Failed to load Stripe.js');
			}
			statusText = 'Waiting for bank authorization in Stripe…';
			const res = await stripe.collectFinancialConnectionsAccounts({
				clientSecret: session.client_secret
			});
			if (res.error) {
				throw new Error(res.error.message || 'Stripe authorization failed');
			}
			const fcAccounts = res.financialConnectionsSession?.accounts ?? [];
			if (fcAccounts.length === 0) {
				statusText = null;
				errorMsg = 'No bank accounts were selected.';
				return;
			}

			statusText = 'Saving connected accounts…';
			const payload: StripeCompleteAccountPayload[] = fcAccounts.map((a) => ({
				id: a.id,
				institution_name: a.institution_name,
				display_name: a.display_name || a.institution_name,
				last4: a.last4 ?? null,
				category: a.category,
				subcategory: a.subcategory,
				status: a.status
			}));
			const completed = await completeStripeLink(payload);
			const saved = completed.accounts ?? [];
			// Every returned account already maps to a budget account (an in-place
			// relink or a reconnect of a known connection) — skip the picker.
			if (saved.length > 0 && saved.every((a) => Boolean(a.budget_account_id))) {
				onReconnected?.(completed.workflow_ids?.[0]);
				onClose();
				return;
			}
			rows = buildPickerRows(saved);
			step = 'pick';
		} catch (e) {
			errorMsg = e instanceof Error ? e.message : 'Failed to connect via Stripe';
		} finally {
			busy = false;
			statusText = null;
		}
	}

	async function handleLinkSubmit(e: Event) {
		e.preventDefault();
		const selected = rows.filter((r) => r.selected);
		if (selected.length === 0) {
			errorMsg = 'Select at least one account to link.';
			return;
		}
		busy = true;
		errorMsg = null;
		try {
			const mappings: LinkStripeAccountMapping[] = selected.map((r) => ({
				stripe_account_id: r.stripeAccountId,
				budget_account_id: r.budgetAccountId ? r.budgetAccountId : null,
				replace_existing_feed: isReplacingFeed(r.budgetAccountId),
				name: r.name.trim() || 'Connected Account',
				type: r.type,
				card_mode: r.type === 'credit_card' ? r.cardMode : 'PAY_IN_FULL'
			}));
			const res = await linkStripeAccounts(mappings, {
				replace_existing_feed: anyReplacingFeed,
				cutover_date: cutoverOverride.trim() || null
			});
			onLinked(mappings.length, res.workflow_ids?.[0]);
			onClose();
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to link Stripe accounts';
		} finally {
			busy = false;
		}
	}
</script>

<dialog
	bind:this={dialogEl}
	oncancel={(e) => {
		e.preventDefault();
		onClose();
	}}
	class="m-auto w-full max-w-2xl rounded-xl border border-slate-200 bg-white p-0 text-slate-900 shadow-2xl backdrop:bg-slate-900/50 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-100"
>
	<div class="flex items-center justify-between border-b border-slate-200 px-5 py-4 dark:border-slate-700">
		<div>
			<h2 class="text-base font-semibold">
				{relinkInstitutionName ? `Relink ${relinkInstitutionName} (Stripe)` : 'Connect Bank via Stripe'}
			</h2>
			<p class="text-xs text-slate-500 dark:text-slate-400">
				Powered by Stripe Financial Connections (transactions sync only)
			</p>
		</div>
		<button
			type="button"
			onclick={onClose}
			class="rounded-lg px-2 py-1 text-sm text-slate-500 hover:bg-slate-100 dark:hover:bg-slate-800"
		>
			✕
		</button>
	</div>

	<div class="p-5">
		{#if errorMsg}
			<div class="mb-4 rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-sm text-rose-700 dark:border-rose-900/50 dark:bg-rose-950/40 dark:text-rose-300">
				{errorMsg}
			</div>
		{/if}

		{#if step === 'launch'}
			<div class="flex flex-col items-center justify-center py-8 text-center">
				{#if busy}
					<div class="mb-3 h-7 w-7 animate-spin rounded-full border-2 border-indigo-600 border-t-transparent"></div>
					<p class="text-sm text-slate-600 dark:text-slate-300">{statusText || 'Connecting to Stripe…'}</p>
				{:else}
					<p class="mb-4 text-sm text-slate-600 dark:text-slate-300">
						Authorize read-only transaction access for your financial institution.
					</p>
					<button
						type="button"
						onclick={startStripeFlow}
						class="rounded-lg bg-indigo-600 px-4 py-2 text-sm font-medium text-white hover:bg-indigo-700"
					>
						Retry Stripe Connection
					</button>
				{/if}
			</div>
		{:else}
			<form onsubmit={handleLinkSubmit} class="space-y-4">
				<div class="space-y-3 max-h-96 overflow-y-auto pr-1">
					{#each rows as row (row.stripeAccountId)}
						<div class="rounded-lg border border-slate-200 p-3 dark:border-slate-700">
							<div class="flex items-center justify-between gap-3">
								<label class="flex items-center gap-2 text-sm font-medium">
									<input type="checkbox" bind:checked={row.selected} class="rounded" />
									<span>{row.institutionName} · {row.name}</span>
									{#if row.last4}
										<span class="text-xs text-slate-400">••••{row.last4}</span>
									{/if}
								</label>
							</div>
							{#if row.selected}
								<div class="mt-3 grid grid-cols-1 gap-2 sm:grid-cols-3">
									<div>
										<label class="block text-[11px] font-medium text-slate-500">Map to Account</label>
										<select
											value={row.budgetAccountId}
											onchange={(e) => handleBudgetAccountSelect(row, (e.target as HTMLSelectElement).value)}
											class="mt-1 w-full rounded-md border border-slate-300 bg-white px-2 py-1.5 text-xs dark:border-slate-600 dark:bg-slate-800"
										>
											<option value="">Create new budget account</option>
											{#if unlinkedManualAccounts.length > 0}
												<optgroup label="Manual / Unlinked Accounts">
													{#each unlinkedManualAccounts as ex (ex.id)}
														<option value={ex.id}>{ex.name} ({ex.type})</option>
													{/each}
												</optgroup>
											{/if}
											{#if otherFeedAccounts.length > 0}
												<optgroup label="Replace Existing Bank Feed">
													{#each otherFeedAccounts as ex (ex.id)}
														<option value={ex.id}>{ex.name} ({ex.syncProvider ?? 'linked'})</option>
													{/each}
												</optgroup>
											{/if}
										</select>
									</div>
									<div>
										<label class="block text-[11px] font-medium text-slate-500">Display Name</label>
										<input
											type="text"
											bind:value={row.name}
											class="mt-1 w-full rounded-md border border-slate-300 bg-white px-2 py-1.5 text-xs dark:border-slate-600 dark:bg-slate-800"
										/>
									</div>
									<div>
										<label class="block text-[11px] font-medium text-slate-500">Type</label>
										<select
											bind:value={row.type}
											class="mt-1 w-full rounded-md border border-slate-300 bg-white px-2 py-1.5 text-xs dark:border-slate-600 dark:bg-slate-800"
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
							{/if}
						</div>
					{/each}
				</div>

				{#if anyReplacingFeed}
					<div class="rounded-lg border border-amber-200 bg-amber-50 p-3 text-xs text-amber-800 dark:border-amber-900/50 dark:bg-amber-950/30 dark:text-amber-300">
						<p class="font-medium">Migrating from an existing bank feed</p>
						<p class="mt-0.5">
							Optional cutover date (YYYY-MM-DD) — transactions strictly before this date will be skipped.
						</p>
						<input
							type="date"
							bind:value={cutoverOverride}
							class="mt-2 rounded border border-amber-300 bg-white px-2 py-1 text-xs dark:border-amber-700 dark:bg-slate-900"
						/>
					</div>
				{/if}

				<div class="flex items-center justify-end gap-2 border-t border-slate-200 pt-3 dark:border-slate-700">
					<button
						type="button"
						onclick={onClose}
						class="rounded-lg border border-slate-300 px-3 py-1.5 text-xs font-medium hover:bg-slate-50 dark:border-slate-600 dark:hover:bg-slate-800"
					>
						Cancel
					</button>
					<button
						type="submit"
						disabled={busy || selectedCount === 0}
						class="rounded-lg bg-indigo-600 px-4 py-1.5 text-xs font-medium text-white hover:bg-indigo-700 disabled:opacity-50"
					>
						{busy ? 'Linking…' : `Link ${selectedCount} Account${selectedCount === 1 ? '' : 's'}`}
					</button>
				</div>
			</form>
		{/if}
	</div>
</dialog>

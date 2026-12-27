<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { auth } from '$lib/stores/auth.svelte';
	import { demo } from '$lib/stores/demo.svelte';
	import { workspace } from '$lib/stores/workspace.svelte';
	import { fetchCategories } from '$lib/api/budget';
	import {
		fetchPlaidStatus,
		removePlaidItem,
		syncPlaidItem,
		type PlaidItemView,
		type PlaidStatusResponse
	} from '$lib/api/plaid';
	import {
		fetchStripeStatus,
		removeStripeAccount,
		syncStripeAccount,
		type StripeAccountView,
		type StripeStatusResponse
	} from '$lib/api/stripe';
	import { fetchPrivacyStatus, pollPrivacyWorkflow } from '$lib/api/privacy';
	import { fetchAccounts, fetchSolvencyReport } from '$lib/api/transactions';
	import AccountModal from '$lib/components/accounts/AccountModal.svelte';
	import PlaidSetupModal from '$lib/components/accounts/PlaidSetupModal.svelte';
	import PrivacySection from '$lib/components/accounts/PrivacySection.svelte';
	import PrivacySetupModal from '$lib/components/accounts/PrivacySetupModal.svelte';
	import SimpleFINSetupModal from '$lib/components/accounts/SimpleFINSetupModal.svelte';
	import StripeSetupModal from '$lib/components/accounts/StripeSetupModal.svelte';
	import type { PrivacyStatusResponse } from '$lib/types/privacy';
	import type { AccountItem, SolvencyReport } from '$lib/types/transaction';

	let accounts = $state<AccountItem[]>([]);
	let categories = $state<Array<{ id: string; name: string; groupName: string }>>([]);
	let categoryNameById = $derived(new Map(categories.map((c) => [c.id, c.name])));
	let solvency = $state<SolvencyReport | null>(null);
	let plaidStatus = $state<PlaidStatusResponse | null>(null);
	let stripeStatus = $state<StripeStatusResponse | null>(null);
	let privacyStatus = $state<PrivacyStatusResponse | null>(null);
	let privacyModalOpen = $state(false);
	let privacyInitialFeedback = $state<string | null>(null);
	// Bumped after the post-connect initial sync settles so PrivacySection refetches
	// its cards table (it mounted and fetched before the sync had produced anything).
	let privacyCardsRefreshToken = $state(0);
	let loading = $state(true);
	let syncing = $state(false);
	let simplefinModalOpen = $state(false);
	let simplefinAutoDiscover = $state(false);
	let plaidModalOpen = $state(false);
	let plaidInitialItem = $state<PlaidItemView | null>(null);
	let plaidReconnectItem = $state<PlaidItemView | null>(null);
	let plaidItemToRemove = $state<PlaidItemView | null>(null);
	let removePlaidDialogEl = $state<HTMLDialogElement | null>(null);
	let removingPlaidItem = $state(false);
	let stripeModalOpen = $state(false);
	let stripeRelinkInstitution = $state<string | null>(null);
	let stripeAccountToRemove = $state<StripeAccountView | null>(null);
	let removeStripeDialogEl = $state<HTMLDialogElement | null>(null);
	let removingStripeAccount = $state(false);
	let accountModalOpen = $state(false);
	let editingAccount = $state<AccountItem | null>(null);
	let statusMessage = $state<string | null>(null);

	let cashAndCreditAccounts = $derived(
		accounts.filter((a) => a.type !== 'investment' && a.type !== 'crypto' && a.type !== 'loan')
	);
	let trackingAccounts = $derived(
		accounts.filter((a) => a.type === 'investment' || a.type === 'crypto' || a.type === 'loan')
	);
	let cashAndCreditTotal = $derived(
		cashAndCreditAccounts.reduce((sum, a) => sum + a.currentBalance, 0)
	);
	let trackingTotal = $derived(trackingAccounts.reduce((sum, a) => sum + a.currentBalance, 0));
	let reservationByAccountId = $derived(
		new Map((solvency?.accountReservations ?? []).map((r) => [r.accountId, r]))
	);
	let linkedSimpleFINIds = $derived(
		Array.from(
			new Set(
				accounts.flatMap((a) => [
					...(a.externalAccountId ? [a.externalAccountId] : []),
					...(a.simplefinExternalIds ?? [])
				])
			)
		)
	);
	let accountById = $derived(new Map(accounts.map((a) => [a.id, a])));

	function linkedPlaidAccountNames(item: PlaidItemView): string[] {
		return item.accounts
			.filter((pa) => Boolean(pa.budget_account_id))
			.map((pa) => accountById.get(pa.budget_account_id!)?.name ?? pa.name);
	}

	function fmtMoney(n: number): string {
		const abs = Math.abs(n).toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		});
		return n < 0 ? `-$${abs}` : `$${abs}`;
	}

	function openAddAccount() {
		if (!workspace.isOwner) return;
		editingAccount = null;
		accountModalOpen = true;
	}

	function openEditAccount(acct: AccountItem) {
		if (!workspace.isOwner) return;
		editingAccount = acct;
		accountModalOpen = true;
	}

	function handleCardKeydown(e: KeyboardEvent, acct: AccountItem) {
		if (!workspace.isOwner) return;
		if (e.key === 'Enter' || e.key === ' ') {
			e.preventDefault();
			openEditAccount(acct);
		}
	}

	async function loadAccounts() {
		await auth.ready();
		if (!auth.isAuthenticated && !auth.canAccessOffline) {
			void goto('/login');
			return;
		}
		loading = true;
		try {
			const [accts, solv, cats, pStatus, sStatus, privStatus] = await Promise.all([
				fetchAccounts(),
				fetchSolvencyReport().catch(() => null),
				fetchCategories(undefined, true).catch(() => []),
				fetchPlaidStatus().catch(() => null),
				fetchStripeStatus().catch(() => null),
				fetchPrivacyStatus().catch(() => null)
			]);
			accounts = accts;
			solvency = solv;
			categories = cats;
			plaidStatus = pStatus;
			stripeStatus = sStatus;
			privacyStatus = privStatus;
		} catch (err) {
			statusMessage = err instanceof Error ? err.message : 'Failed to load accounts';
		} finally {
			loading = false;
		}
	}

	async function handlePrivacyConnected(
		status: PrivacyStatusResponse & { workflow_id?: string }
	): Promise<void> {
		// The initial-sync poll can run for ~20s; if the user switches workspace or
		// resets the demo while it is in flight, none of its results may land here.
		const scopeKey = `${workspace.activeWorkspaceId}:${demo.dataVersion}`;
		const stillInScope = () =>
			`${workspace.activeWorkspaceId}:${demo.dataVersion}` === scopeKey;

		privacyStatus = status;
		privacyInitialFeedback = 'Connected to Privacy.com. Initial sync started.';
		if (status.workflow_id) {
			try {
				await pollPrivacyWorkflow(status.workflow_id);
				if (!stillInScope()) return;
				privacyInitialFeedback = 'Connected to Privacy.com. Initial sync completed.';
			} catch (err) {
				if (!stillInScope()) return;
				privacyInitialFeedback = `Connected to Privacy.com, but the initial sync failed: ${
					err instanceof Error ? err.message : 'unknown error'
				}`;
			}
		}
		// loadAccounts() refreshes privacyStatus (no second fetchPrivacyStatus call
		// needed) and bumps the refresh token so PrivacySection refetches the cards
		// the initial sync just produced.
		privacyCardsRefreshToken += 1;
		await loadAccounts();
	}

	async function handleSyncNow() {
		syncing = true;
		statusMessage = null;
		try {
			const res = await demo.triggerSyncAndPoll();
			if (res?.status === 'FAILED') {
				statusMessage = res.last_error || 'Bank sync workflow failed.';
			} else if (demo.syncMessage) {
				statusMessage = demo.syncMessage;
			} else {
				statusMessage = 'Bank sync completed.';
			}
			await loadAccounts();
		} catch (err) {
			statusMessage = err instanceof Error ? err.message : 'Failed to trigger bank sync';
		} finally {
			syncing = false;
		}
	}

	async function handleSyncPlaidItem(item: PlaidItemView) {
		syncing = true;
		statusMessage = null;
		try {
			const res = await syncPlaidItem(item.id);
			if (res.workflow_id) {
				await demo.triggerSyncAndPoll(res.workflow_id);
			}
			statusMessage = demo.syncMessage || `Synced ${item.institution_name}.`;
			await loadAccounts();
		} catch (err) {
			statusMessage = err instanceof Error ? err.message : 'Failed to sync Plaid item';
		} finally {
			syncing = false;
		}
	}

	async function handleConfirmRemovePlaidItem() {
		if (!plaidItemToRemove) return;
		removingPlaidItem = true;
		statusMessage = null;
		try {
			await removePlaidItem(plaidItemToRemove.id);
			statusMessage = `Disconnected ${plaidItemToRemove.institution_name}. Historical accounts & transactions were preserved.`;
			removePlaidDialogEl?.close();
			plaidItemToRemove = null;
			await loadAccounts();
		} catch (err) {
			statusMessage = err instanceof Error ? err.message : 'Failed to remove Plaid connection';
		} finally {
			removingPlaidItem = false;
		}
	}

	async function handleSyncStripeAccount(sa: StripeAccountView) {
		syncing = true;
		statusMessage = null;
		try {
			const res = await syncStripeAccount(sa.id);
			if (res.workflow_id) {
				await demo.triggerSyncAndPoll(res.workflow_id);
			}
			statusMessage = demo.syncMessage || `Synced ${sa.display_name}.`;
			await loadAccounts();
		} catch (err) {
			statusMessage = err instanceof Error ? err.message : 'Failed to sync Stripe account';
		} finally {
			syncing = false;
		}
	}

	async function handleConfirmRemoveStripeAccount() {
		if (!stripeAccountToRemove) return;
		removingStripeAccount = true;
		statusMessage = null;
		try {
			await removeStripeAccount(stripeAccountToRemove.id);
			statusMessage = `Disconnected ${stripeAccountToRemove.display_name}. Historical accounts & transactions were preserved.`;
			removeStripeDialogEl?.close();
			stripeAccountToRemove = null;
			await loadAccounts();
		} catch (err) {
			statusMessage = err instanceof Error ? err.message : 'Failed to remove Stripe connection';
		} finally {
			removingStripeAccount = false;
		}
	}

	let lastLoadKey = $state('');
	let stripeAtSeatLimit = $derived(
		Boolean(
			stripeStatus &&
				stripeStatus.configured &&
				stripeStatus.stripe_enabled &&
				stripeStatus.active_institutions_count >= stripeStatus.stripe_max_connections
		)
	);
	let plaidAtSeatLimit = $derived(
		Boolean(
			plaidStatus &&
				plaidStatus.configured &&
				plaidStatus.plaid_enabled &&
				plaidStatus.active_items_count >= plaidStatus.max_allowed_items
		)
	);
	$effect(() => {
		const key = `${demo.dataVersion}:${workspace.activeWorkspaceId}`;
		if (key !== lastLoadKey && auth.isAuthenticated) {
			const hadPrior = lastLoadKey !== '';
			lastLoadKey = key;
			if (hadPrior) {
				// Privacy connect state is per-workspace: drop the previous
				// workspace's banner/modal so they cannot bleed across a switch.
				privacyInitialFeedback = null;
				privacyModalOpen = false;
				void loadAccounts();
			}
		}
	});

	onMount(() => {
		void loadAccounts();
	});
</script>

{#snippet accountCard(acct: AccountItem)}
	{@const reservation = reservationByAccountId.get(acct.id)}
	{@const unreservedBalance = reservation ? acct.currentBalance - reservation.reservedTotal : null}
	<div
		role={workspace.isOwner ? 'button' : undefined}
		tabindex={workspace.isOwner ? 0 : undefined}
		onclick={() => openEditAccount(acct)}
		onkeydown={(e) => handleCardKeydown(e, acct)}
		class="group bg-surface border border-border rounded-xl p-4 space-y-2.5 shadow-xs transition-colors {workspace.isOwner
			? 'cursor-pointer hover:border-accent-pop/50'
			: ''}"
	>
		<div class="flex items-center justify-between gap-3">
			<div class="min-w-0">
				<div class="flex flex-wrap items-center gap-2">
					<h3 class="text-sm font-semibold text-ink-primary group-hover:text-accent-pop transition-colors truncate">
						{acct.name}
					</h3>
					<span class="text-[11px] uppercase px-1.5 py-0.5 rounded bg-subtle text-ink-secondary">
						{acct.type.replace('_', ' ')}
					</span>
					<span
						class="text-[10px] font-medium px-1.5 py-0.5 rounded border {acct.syncProvider === 'plaid' ||
						acct.syncProvider === 'stripe' ||
						acct.syncProvider === 'simplefin' ||
						acct.externalAccountId ||
						(acct.simplefinLinkedCount ?? 0) > 0 ||
						acct.simplefinOrgKey
							? 'bg-accent-tint text-accent-pop border-accent-pop/30'
							: 'bg-subtle text-ink-secondary border-border'}"
					>
						{acct.syncProvider === 'plaid'
							? acct.plaidInstitutionName
								? `Plaid · ${acct.plaidInstitutionName}`
								: 'Plaid'
							: acct.syncProvider === 'stripe'
								? acct.stripeInstitutionName
									? `Stripe · ${acct.stripeInstitutionName}`
									: 'Stripe'
								: acct.syncProvider === 'simplefin' ||
									  acct.externalAccountId ||
									  (acct.simplefinLinkedCount ?? 0) > 0 ||
									  acct.simplefinOrgKey
									? (acct.simplefinLinkedCount ?? 0) > 1
										? `SimpleFIN · ${acct.simplefinLinkedCount} wallets`
										: 'SimpleFIN'
									: 'Manual'}
					</span>
					{#if acct.simplefinBalanceOnly}
						<span class="text-[10px] font-medium px-1.5 py-0.5 rounded bg-subtle border border-border text-ink-secondary">
							Balance-only
						</span>
					{/if}
					{#if acct.simplefinOrgKey}
						<span class="text-[10px] font-medium px-1.5 py-0.5 rounded bg-subtle border border-border text-ink-secondary">
							Auto-enroll
						</span>
					{/if}
					{#if acct.syncProvider === 'plaid' && acct.plaidItemStatus === 'login_required'}
						<span class="text-[10px] font-semibold px-1.5 py-0.5 rounded bg-status-warn-bg text-status-warn">
							Reconnect Required
						</span>
					{/if}
					{#if acct.syncProvider === 'stripe' && (acct.stripeAccountStatus === 'upcoming_deactivation' || acct.stripeAccountStatus === 'deactivated' || acct.stripeAccountStatus === 'disconnected')}
						<span class="text-[10px] font-semibold px-1.5 py-0.5 rounded bg-status-warn-bg text-status-warn">
							{acct.stripeAccountStatus === 'upcoming_deactivation' ? 'Expiring Soon' : 'Needs Re-auth'}
						</span>
					{/if}
					{#if workspace.isOwner}
						<span class="text-[11px] text-ink-muted opacity-0 group-hover:opacity-100 transition-opacity">
							Edit
						</span>
					{/if}
				</div>
				<p class="text-xs text-ink-secondary mt-1">
					{#if acct.type === 'investment' || acct.type === 'crypto' || acct.type === 'loan'}
						Balance Tracked
					{:else if acct.type === 'credit_card'}
						{acct.cardMode === 'DEBT_PAYDOWN' ? 'Debt Paydown' : 'Pay In Full'}
					{:else}
						In Monthly Budget
					{/if}
					{#if (acct.type === 'credit_card' || acct.type === 'loan') && acct.aprPercentage > 0}
						• {acct.aprPercentage.toFixed(2)}% APR
					{/if}
				</p>
				{#if acct.debtPayoffCategoryId && (acct.type === 'loan' || (acct.type === 'credit_card' && acct.cardMode === 'DEBT_PAYDOWN'))}
					<p class="mt-1">
						<span class="inline-flex items-center gap-1 rounded bg-surface-muted px-1.5 py-0.5 text-[10px] font-medium text-ink-secondary border border-border/70">
							Linked to: {categoryNameById.get(acct.debtPayoffCategoryId) ?? 'Budget Category'}
						</span>
					</p>
				{/if}
			</div>
			<div class="text-right shrink-0">
				<span class="text-base font-mono font-semibold {acct.currentBalance < 0 ? 'text-status-danger' : 'text-status-good'}">
					{fmtMoney(acct.currentBalance)}
				</span>
			</div>
		</div>

		{#if reservation && reservation.funds.length > 0}
			<div
				data-testid="account-fund-reservations"
				class="pt-2.5 border-t border-border/80 space-y-1.5 text-xs"
			>
				<div class="flex flex-wrap items-center justify-between gap-2">
					<span class="text-ink-secondary">
						Reserved in Funds:
						<strong class="font-mono text-ink-primary">{fmtMoney(reservation.reservedTotal)}</strong>
					</span>
					<span
						class="font-mono font-semibold {unreservedBalance !== null && unreservedBalance < 0
							? 'text-status-danger'
							: 'text-status-good'}"
					>
						Unreserved: {fmtMoney(unreservedBalance ?? 0)}
					</span>
				</div>
				{#if unreservedBalance !== null && unreservedBalance < -0.005}
					<p class="text-[11px] font-medium text-status-danger bg-status-danger-bg rounded-md px-2 py-1">
						Over-reserved by {fmtMoney(Math.abs(unreservedBalance))} — reserved funds exceed this account's balance.
					</p>
				{/if}
				<div class="flex flex-wrap gap-1.5 pt-0.5">
					{#each reservation.funds as fund (fund.categoryId)}
						<span class="inline-flex items-center gap-1 rounded-full bg-subtle border border-border px-2 py-0.5 text-[11px] text-ink-secondary">
							<span>{fund.name}:</span>
							<span class="font-mono font-medium text-ink-primary">{fmtMoney(fund.balance)}</span>
						</span>
					{/each}
				</div>
			</div>
		{/if}
	</div>
{/snippet}

<div class="max-w-5xl mx-auto p-4 sm:p-6 space-y-6">
	<div class="flex flex-wrap items-center justify-between gap-4">
		<div>
			<h2 class="text-xl font-bold text-ink-primary">Accounts</h2>
			<p class="text-xs text-ink-secondary">
				Cash &amp; credit accounts, reserved sinking funds, investment/loan tracking, SimpleFIN, and Plaid links
			</p>
		</div>

		<div class="flex flex-wrap items-center gap-2">
			{#if workspace.canEdit}
				<button
					type="button"
					onclick={handleSyncNow}
					disabled={syncing || demo.syncStatus === 'running' || demo.syncStatus === 'retrying'}
					class="text-xs px-3 py-1.5 rounded-lg bg-surface hover:bg-surface-hover text-ink-primary border border-border disabled:opacity-50 transition-colors"
				>
					{syncing || demo.syncStatus === 'running' || demo.syncStatus === 'retrying' ? 'Syncing...' : 'Sync Now'}
				</button>
			{/if}
			{#if workspace.isOwner}
				{#if !demo.isDemo}
					{#if plaidStatus?.configured && plaidStatus?.plaid_enabled}
						<button
							type="button"
							data-testid="connect-plaid-btn"
							disabled={plaidAtSeatLimit}
							title={plaidAtSeatLimit
								? 'All Plaid seats are in use — contact your platform administrator to add more seats.'
								: 'Connect a bank or Venmo account via Plaid'}
							onclick={() => {
								plaidInitialItem = null;
								plaidReconnectItem = null;
								plaidModalOpen = true;
							}}
							class="text-xs px-3 py-1.5 rounded-lg bg-surface hover:bg-surface-hover text-ink-primary border border-border disabled:opacity-50 disabled:cursor-not-allowed transition-colors"
						>
							Connect Plaid ({plaidStatus.active_items_count}/{plaidStatus.max_allowed_items})
						</button>
					{:else}
						<button
							type="button"
							data-testid="connect-plaid-disabled-btn"
							disabled
							title={!plaidStatus || !plaidStatus.configured
								? 'Plaid is not configured yet — contact your platform administrator to enable Plaid.'
								: 'Plaid is disabled for this workspace — contact your platform administrator to enable it and assign seats.'}
							class="text-xs px-3 py-1.5 rounded-lg bg-surface text-ink-muted border border-border opacity-60 cursor-not-allowed"
						>
							Connect Plaid
						</button>
					{/if}
					{#if stripeStatus?.configured && stripeStatus?.stripe_enabled}
						<button
							type="button"
							data-testid="connect-stripe-btn"
							disabled={stripeAtSeatLimit}
							title={stripeAtSeatLimit
								? 'All Stripe institution seats are in use — contact your platform administrator to increase your limit.'
								: 'Connect a bank account via Stripe Financial Connections'}
							onclick={() => {
								stripeRelinkInstitution = null;
								stripeModalOpen = true;
							}}
							class="text-xs px-3 py-1.5 rounded-lg bg-surface hover:bg-surface-hover text-ink-primary border border-border disabled:opacity-50 disabled:cursor-not-allowed transition-colors"
						>
							Connect Stripe ({stripeStatus.active_institutions_count}/{stripeStatus.stripe_max_connections})
						</button>
					{:else}
						<button
							type="button"
							data-testid="connect-stripe-disabled-btn"
							disabled
							title={!stripeStatus || !stripeStatus.configured
								? 'Stripe Financial Connections is not configured yet.'
								: 'Stripe Financial Connections is disabled for this workspace — contact your platform administrator.'}
							class="text-xs px-3 py-1.5 rounded-lg bg-surface text-ink-muted border border-border opacity-60 cursor-not-allowed"
						>
							Connect Stripe
						</button>
					{/if}
				{/if}
				{#if privacyStatus && !privacyStatus.connected}
					<button
						type="button"
						data-testid="connect-privacy-btn"
						onclick={() => (privacyModalOpen = true)}
						class="text-xs px-3 py-1.5 rounded-lg bg-surface hover:bg-surface-hover text-ink-primary border border-border transition-colors"
					>
						Connect Privacy
					</button>
				{/if}
				<button
					type="button"
					data-tip-anchor="accounts-connect"
					onclick={() => {
						simplefinAutoDiscover = false;
						simplefinModalOpen = true;
					}}
					class="text-xs px-3 py-1.5 rounded-lg bg-surface hover:bg-surface-hover text-ink-primary border border-border transition-colors"
				>
					{demo.simplefin.connected && !demo.isDemo ? 'Link SimpleFIN Accounts' : 'Connect SimpleFIN'}
				</button>
				<button
					type="button"
					data-tip-anchor="accounts-add-manual"
					onclick={openAddAccount}
					class="text-xs px-3 py-1.5 rounded-lg bg-accent-primary hover:opacity-90 text-accent-primary-text font-semibold transition-opacity"
				>
					+ Add Account
				</button>
			{:else}
				<span
					data-testid="accounts-readonly-badge"
					class="text-[11px] font-medium px-2.5 py-1 rounded-full bg-subtle border border-border text-ink-secondary"
				>
					Accounts Read-Only ({workspace.currentRole === 'read_only' ? 'View-Only' : 'Member'})
				</span>
			{/if}
		</div>
	</div>

	{#if statusMessage}
		<div class="bg-surface border border-border text-ink-primary text-xs px-3 py-2 rounded-lg">
			{statusMessage}
		</div>
	{/if}

	{#if !demo.isDemo && workspace.isOwner && plaidStatus && (!plaidStatus.configured || !plaidStatus.plaid_enabled || plaidAtSeatLimit)}
		<div
			data-testid="plaid-setup-hint-banner"
			class="bg-surface border border-border text-ink-secondary text-xs px-3.5 py-2.5 rounded-lg flex flex-wrap items-center justify-between gap-2"
		>
			<span>
				{#if !plaidStatus.configured}
					<strong class="text-ink-primary">Plaid is not configured on this server.</strong>
					Contact your platform administrator to configure Plaid credentials and enable access.
				{:else if !plaidStatus.plaid_enabled}
					<strong class="text-ink-primary">Plaid is not enabled for this workspace.</strong>
					Contact your platform administrator to enable Plaid or add seats{plaidStatus.max_allowed_items > 0
						? ` (currently ${plaidStatus.max_allowed_items} allocated, toggle switched off)`
						: ''}.
				{:else}
					<strong class="text-ink-primary">
						All Plaid seats are in use ({plaidStatus.active_items_count} / {plaidStatus.max_allowed_items}).
					</strong>
					Contact your platform administrator to add more Plaid seats for this workspace.
				{/if}
				{#if auth.isPlatformAdmin}
					<a href="/admin" class="underline text-accent-pop font-medium ml-1">Open Platform Admin &rarr;</a>
				{/if}
			</span>
		</div>
	{/if}

	{#if !demo.isDemo && plaidStatus && plaidStatus.items.length > 0}
		<section data-testid="plaid-connections-section" class="bg-surface border border-border rounded-xl p-4 space-y-3">
			<div class="flex flex-wrap items-center justify-between gap-2">
				<div>
					<h3 class="text-xs font-semibold uppercase tracking-wider text-ink-secondary">
						Plaid Connections ({plaidStatus.active_items_count} / {plaidStatus.max_allowed_items})
					</h3>
				</div>
			</div>
			<div class="grid grid-cols-1 md:grid-cols-2 gap-2.5">
				{#each plaidStatus.items as item (item.id)}
					{@const mappedNames = linkedPlaidAccountNames(item)}
					<div
						data-testid="plaid-connection-card-{item.id}"
						class="rounded-lg border border-border bg-subtle p-3 flex flex-wrap items-center justify-between gap-2"
					>
						<div>
							<div class="flex items-center gap-2">
								<span class="text-xs font-semibold text-ink-primary">{item.institution_name}</span>
								<span
									class="text-[10px] font-semibold px-2 py-0.5 rounded-full {item.status === 'active'
										? 'bg-status-good-bg text-status-good'
										: item.status === 'login_required'
											? 'bg-status-warn-bg text-status-warn'
											: 'bg-status-danger-bg text-status-danger'}"
								>
									{item.status === 'login_required' ? 'Reconnect Required' : item.status}
								</span>
							</div>
							<p class="text-[11px] text-ink-secondary mt-0.5">
								{#if mappedNames.length > 0}
									{mappedNames.join(', ')}
								{:else}
									{item.accounts.length} {item.accounts.length === 1 ? 'account' : 'accounts'} (not mapped)
								{/if}
								{item.last_synced_at ? ` • Synced ${new Date(item.last_synced_at).toLocaleString()}` : ''}
							</p>
						</div>
						<div class="flex items-center gap-1.5">
							{#if workspace.isOwner && item.status === 'login_required'}
								<button
									type="button"
									data-testid="plaid-reconnect-btn-{item.id}"
									onclick={() => {
										plaidInitialItem = null;
										plaidReconnectItem = item;
										plaidModalOpen = true;
									}}
									class="text-[11px] px-2.5 py-1 rounded-md bg-status-warn-bg text-status-warn border border-status-warn/40 font-semibold"
								>
									Reconnect
								</button>
							{/if}
							{#if workspace.isOwner && item.status === 'active'}
								<button
									type="button"
									onclick={() => {
										plaidReconnectItem = null;
										plaidInitialItem = item;
										plaidModalOpen = true;
									}}
									class="text-[11px] px-2 py-1 rounded-md border border-border bg-surface text-ink-primary hover:bg-surface-hover"
								>
									Link Accounts
								</button>
							{/if}
							{#if workspace.canEdit && item.status === 'active'}
								<button
									type="button"
									disabled={syncing}
									onclick={() => void handleSyncPlaidItem(item)}
									class="text-[11px] px-2 py-1 rounded-md border border-border bg-surface text-ink-primary hover:bg-surface-hover disabled:opacity-40"
								>
									Sync
								</button>
							{/if}
							{#if workspace.isOwner}
								<button
									type="button"
									onclick={() => {
										plaidItemToRemove = item;
										removePlaidDialogEl?.showModal();
									}}
									class="text-[11px] px-2 py-1 rounded-md text-status-danger hover:bg-status-danger-bg"
								>
									Remove
								</button>
							{/if}
						</div>
					</div>
				{/each}
			</div>
		</section>
	{/if}

	{#if !demo.isDemo && stripeStatus && stripeStatus.institutions.length > 0}
		<section data-testid="stripe-connections-section" class="bg-surface border border-border rounded-xl p-4 space-y-3">
			<div class="flex items-center justify-between">
				<h3 class="text-xs font-semibold uppercase tracking-wider text-ink-secondary">
					Stripe Financial Connections ({stripeStatus.active_institutions_count} / {stripeStatus.stripe_max_connections} institutions)
				</h3>
			</div>
			<div class="space-y-3">
				{#each stripeStatus.institutions as grp (grp.institution_name)}
					<div class="rounded-lg border border-border bg-subtle p-3 space-y-2">
						<div class="flex flex-wrap items-center justify-between gap-2">
							<div class="flex items-center gap-2">
								<span class="text-sm font-semibold text-ink-primary">{grp.institution_name}</span>
								<span
									class="text-[10px] font-semibold px-2 py-0.5 rounded-full {grp.status === 'active'
										? 'bg-status-good-bg text-status-good'
										: grp.status === 'upcoming_deactivation'
											? 'bg-status-warn-bg text-status-warn'
											: 'bg-status-danger-bg text-status-danger'}"
								>
									{grp.status === 'active'
										? 'Active'
										: grp.status === 'upcoming_deactivation'
											? 'Expiring Soon'
											: 'Needs Re-auth'}
								</span>
							</div>
							{#if workspace.isOwner && grp.status !== 'active'}
								<button
									type="button"
									onclick={() => {
										stripeRelinkInstitution = grp.institution_name;
										stripeModalOpen = true;
									}}
									class="text-[11px] px-2.5 py-1 rounded-md bg-accent-primary text-accent-primary-text font-medium hover:opacity-90"
								>
									Relink
								</button>
							{/if}
						</div>
						<div class="space-y-1.5">
							{#each grp.accounts as sa (sa.id)}
								<div class="flex flex-wrap items-center justify-between gap-2 rounded-md border border-border/70 bg-surface px-3 py-2 text-xs">
									<div>
										<span class="font-medium text-ink-primary">{sa.display_name}</span>
										{#if sa.last4}
											<span class="text-ink-muted ml-1">••••{sa.last4}</span>
										{/if}
										{#if sa.budget_account_id}
											<span class="ml-2 text-ink-secondary">
												→ {accountById.get(sa.budget_account_id)?.name ?? 'Linked Account'}
											</span>
										{:else}
											<span class="ml-2 text-status-warn">Unmapped</span>
										{/if}
									</div>
									<div class="flex items-center gap-1.5">
										{#if workspace.canEdit && sa.budget_account_id && (sa.status === 'active' || sa.status === 'upcoming_deactivation')}
											<button
												type="button"
												disabled={syncing}
												onclick={() => void handleSyncStripeAccount(sa)}
												class="text-[11px] px-2 py-1 rounded-md border border-border bg-surface text-ink-primary hover:bg-surface-hover disabled:opacity-40"
											>
												Sync
											</button>
										{/if}
										{#if workspace.isOwner}
											<button
												type="button"
												onclick={() => {
													stripeAccountToRemove = sa;
													removeStripeDialogEl?.showModal();
												}}
												class="text-[11px] px-2 py-1 rounded-md text-status-danger hover:bg-status-danger-bg"
											>
												Remove
											</button>
										{/if}
									</div>
								</div>
							{/each}
						</div>
					</div>
				{/each}
			</div>
		</section>
	{/if}

	{#if solvency}
		<div class="grid grid-cols-1 sm:grid-cols-3 gap-3">
			<div class="bg-surface border border-border rounded-xl p-3.5 shadow-xs">
				<p class="text-xs text-ink-secondary">Total Liquid Cash</p>
				<p class="text-lg font-mono font-semibold text-status-good">{fmtMoney(solvency.totalLiquidCash)}</p>
			</div>
			<div class="bg-surface border border-border rounded-xl p-3.5 shadow-xs">
				<p class="text-xs text-ink-secondary">Pay-In-Full Card Debt</p>
				<p class="text-lg font-mono font-semibold text-ink-primary">{fmtMoney(solvency.totalCreditCardDebt)}</p>
			</div>
			<div class="bg-surface border border-border rounded-xl p-3.5 shadow-xs">
				<p class="text-xs text-ink-secondary">Solvency Buffer</p>
				<p class="text-lg font-mono font-semibold {solvency.isFloatingDebt ? 'text-status-danger' : 'text-status-good'}">
					{fmtMoney(solvency.solvencyBuffer)}
				</p>
			</div>
		</div>
	{/if}

	{#if loading}
		<div class="text-sm text-ink-secondary py-8 text-center">Loading accounts...</div>
	{:else if accounts.length === 0}
		<div class="text-sm text-ink-secondary py-10 text-center border border-dashed border-border rounded-xl bg-surface/50">
			No accounts yet. Click "+ Add Account" to track an account manually or "Connect SimpleFIN" to link your bank.
		</div>
	{:else}
		<div data-tip-anchor="accounts-list" class="space-y-6">
			{#if cashAndCreditAccounts.length > 0}
				<section class="space-y-2.5">
					<div class="flex items-center justify-between px-1">
						<h3 class="text-xs font-semibold uppercase tracking-wider text-ink-secondary">
							Cash &amp; Credit Accounts ({cashAndCreditAccounts.length})
						</h3>
						<span class="text-xs font-mono font-medium {cashAndCreditTotal < 0 ? 'text-status-danger' : 'text-status-good'}">
							Net: {fmtMoney(cashAndCreditTotal)}
						</span>
					</div>
					<div class="grid grid-cols-1 md:grid-cols-2 gap-3">
						{#each cashAndCreditAccounts as acct (acct.id)}
							{@render accountCard(acct)}
						{/each}
					</div>
				</section>
			{/if}

			{#if trackingAccounts.length > 0}
				<section class="space-y-2.5">
					<div class="flex items-center justify-between px-1">
						<h3 class="text-xs font-semibold uppercase tracking-wider text-ink-secondary">
							Investments &amp; Loans ({trackingAccounts.length})
						</h3>
						<span class="text-xs font-mono font-medium {trackingTotal < 0 ? 'text-status-danger' : 'text-ink-primary'}">
							Net: {fmtMoney(trackingTotal)}
						</span>
					</div>
					<div class="grid grid-cols-1 md:grid-cols-2 gap-3">
						{#each trackingAccounts as acct (acct.id)}
							{@render accountCard(acct)}
						{/each}
					</div>
				</section>
			{/if}
		</div>
	{/if}

	{#if privacyStatus?.connected}
		<PrivacySection
			status={privacyStatus}
			externalFeedback={privacyInitialFeedback}
			refreshToken={privacyCardsRefreshToken}
			onStatusChange={(next) => (privacyStatus = next)}
			onDisconnected={() => {
				privacyStatus = privacyStatus ? { ...privacyStatus, connected: false } : null;
				privacyInitialFeedback = null;
				statusMessage = 'Privacy.com disconnected. Historical clearing transactions were preserved.';
			}}
		/>
	{/if}
</div>

<AccountModal
	open={accountModalOpen}
	{editingAccount}
	{categories}
	simplefinConnected={demo.simplefin.connected && !demo.isDemo}
	plaidConfigured={plaidStatus?.configured ?? false}
	plaidEnabled={plaidStatus?.plaid_enabled ?? false}
	plaidItemsCount={plaidStatus?.active_items_count ?? 0}
	plaidMaxItems={plaidStatus?.max_allowed_items ?? 0}
	isPlatformAdmin={auth.isPlatformAdmin}
	isDemoMode={demo.isDemo}
	onOpenSimpleFIN={() => {
		accountModalOpen = false;
		editingAccount = null;
		simplefinAutoDiscover = demo.simplefin.connected && !demo.isDemo;
		simplefinModalOpen = true;
	}}
	onOpenPlaid={() => {
		accountModalOpen = false;
		editingAccount = null;
		plaidInitialItem = null;
		plaidReconnectItem = null;
		plaidModalOpen = true;
	}}
	onClose={() => {
		accountModalOpen = false;
		editingAccount = null;
	}}
	onSaved={(msg) => {
		accountModalOpen = false;
		editingAccount = null;
		if (msg) statusMessage = msg;
		void loadAccounts();
	}}
/>

<SimpleFINSetupModal
	open={simplefinModalOpen}
	existingAccounts={accounts}
	linkedExternalIds={linkedSimpleFINIds}
	autoDiscover={simplefinAutoDiscover}
	onClose={() => {
		simplefinModalOpen = false;
		simplefinAutoDiscover = false;
	}}
	onLinked={(count) => {
		if (count && count > 0) {
			statusMessage = `Linked ${count} ${count === 1 ? 'account' : 'accounts'} via SimpleFIN — running initial bank sync...`;
		}
		void demo.load().catch(() => {});
		void loadAccounts();
	}}
/>

<PlaidSetupModal
	open={plaidModalOpen}
	existingAccounts={accounts}
	initialItem={plaidInitialItem}
	reconnectItem={plaidReconnectItem}
	isTrialMode={plaidStatus?.global_trial_mode ?? false}
	onClose={() => {
		plaidModalOpen = false;
		plaidInitialItem = null;
		plaidReconnectItem = null;
	}}
	onLinked={(count, workflowId) => {
		statusMessage = `Linked ${count} ${count === 1 ? 'account' : 'accounts'} via Plaid — running initial sync...`;
		if (workflowId) {
			void demo.triggerSyncAndPoll(workflowId).then(() => loadAccounts());
		} else {
			void loadAccounts();
		}
	}}
	onReconnected={(workflowId) => {
		statusMessage = 'Plaid connection re-authenticated — syncing transactions...';
		if (workflowId) {
			void demo.triggerSyncAndPoll(workflowId).then(() => loadAccounts());
		} else {
			void loadAccounts();
		}
	}}
/>

<dialog
	bind:this={removePlaidDialogEl}
	onclose={() => (plaidItemToRemove = null)}
	aria-labelledby="remove-plaid-dialog-title"
	class="rounded-2xl border border-status-danger/40 bg-surface text-ink-primary p-6 shadow-2xl w-full max-w-md backdrop:bg-black/50"
>
	<h2 id="remove-plaid-dialog-title" class="text-base font-bold text-status-danger">
		Remove {plaidItemToRemove?.institution_name}?
	</h2>
	<p class="text-xs text-ink-secondary mt-2 leading-relaxed">
		This disconnects live syncing for <strong class="text-ink-primary">{plaidItemToRemove?.institution_name}</strong>
		while keeping your budget accounts and transactions.
		<strong class="text-ink-primary">Plaid Trial slots are not refunded when an Item is removed</strong> — if you
		only need to re-authenticate, cancel and use <em>Reconnect</em> instead.
	</p>
	<div class="mt-5 flex items-center justify-end gap-2">
		<button
			type="button"
			onclick={() => removePlaidDialogEl?.close()}
			class="rounded-lg border border-border px-3 py-2 text-xs font-medium text-ink-secondary hover:bg-surface-hover"
		>
			Cancel
		</button>
		<button
			type="button"
			disabled={removingPlaidItem}
			onclick={() => void handleConfirmRemovePlaidItem()}
			class="rounded-lg bg-status-danger text-white px-4 py-2 text-xs font-semibold hover:opacity-90 disabled:opacity-40"
		>
			{removingPlaidItem ? 'Removing...' : 'Remove Connection'}
		</button>
	</div>
</dialog>

<StripeSetupModal
	open={stripeModalOpen}
	existingAccounts={accounts}
	relinkInstitutionName={stripeRelinkInstitution}
	onClose={() => {
		stripeModalOpen = false;
		stripeRelinkInstitution = null;
	}}
	onLinked={(count, workflowId) => {
		statusMessage = `Linked ${count} ${count === 1 ? 'account' : 'accounts'} via Stripe — running initial sync...`;
		if (workflowId) {
			void demo.triggerSyncAndPoll(workflowId).then(() => loadAccounts());
		} else {
			void loadAccounts();
		}
	}}
	onReconnected={(workflowId) => {
		statusMessage = 'Stripe connection re-authenticated — syncing transactions...';
		if (workflowId) {
			void demo.triggerSyncAndPoll(workflowId).then(() => loadAccounts());
		} else {
			void loadAccounts();
		}
	}}
/>

<dialog
	bind:this={removeStripeDialogEl}
	onclose={() => (stripeAccountToRemove = null)}
	aria-labelledby="remove-stripe-dialog-title"
	class="rounded-2xl border border-status-danger/40 bg-surface text-ink-primary p-6 shadow-2xl w-full max-w-md backdrop:bg-black/50"
>
	<h2 id="remove-stripe-dialog-title" class="text-base font-bold text-status-danger">
		Disconnect {stripeAccountToRemove?.display_name}?
	</h2>
	<p class="text-xs text-ink-secondary mt-2 leading-relaxed">
		This disconnects <strong class="text-ink-primary">{stripeAccountToRemove?.display_name}</strong> at Stripe
		to stop recurring billing while keeping your budget accounts and historical transactions.
	</p>
	<div class="mt-5 flex items-center justify-end gap-2">
		<button
			type="button"
			onclick={() => removeStripeDialogEl?.close()}
			class="rounded-lg border border-border px-3 py-2 text-xs font-medium text-ink-secondary hover:bg-surface-hover"
		>
			Cancel
		</button>
		<button
			type="button"
			disabled={removingStripeAccount}
			onclick={() => void handleConfirmRemoveStripeAccount()}
			class="rounded-lg bg-status-danger text-white px-4 py-2 text-xs font-semibold hover:opacity-90 disabled:opacity-40"
		>
			{removingStripeAccount ? 'Disconnecting...' : 'Disconnect'}
		</button>
	</div>
</dialog>

<PrivacySetupModal
	open={privacyModalOpen}
	onClose={() => (privacyModalOpen = false)}
	onConnected={(status) => void handlePrivacyConnected(status)}
/>

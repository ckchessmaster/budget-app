<script lang="ts">
	import {
		createPlaidLinkToken,
		exchangePlaidPublicToken,
		linkPlaidAccounts,
		logPlaidLinkEvent,
		markPlaidItemReconnected,
		type LinkPlaidAccountMapping,
		type PlaidAccountView,
		type PlaidItemView
	} from '$lib/api/plaid';
	import {
		runFeedMigrationPreview,
		type FeedMigrationPreviewResult
	} from '$lib/api/migration';
	import MigrationPreviewPanel from './MigrationPreviewPanel.svelte';
	import {
		openPlaidLinkSession,
		PlaidLinkExitError,
		type PlaidLinkOnEventMetadata,
		type PlaidLinkOnExitError,
		type PlaidLinkOnExitMetadata
	} from '$lib/plaid/link';
	import type { AccountItem } from '$lib/types/transaction';

	interface SelectablePlaidAccount {
		plaidAccountId: string;
		selected: boolean;
		budgetAccountId: string; // '' = create new, or existing AccountItem.id
		name: string;
		type: AccountItem['type'];
		cardMode: 'PAY_IN_FULL' | 'DEBT_PAYDOWN';
		mask: string | null;
		currentBalance: string | null;
		alreadyLinked: boolean;
	}

	interface Props {
		open: boolean;
		existingAccounts?: AccountItem[];
		initialItem?: PlaidItemView | null;
		reconnectItem?: PlaidItemView | null;
		isTrialMode?: boolean;
		onClose: () => void;
		onLinked: (count: number, workflowId?: string) => void;
		onReconnected?: (workflowId?: string) => void;
	}

	let {
		open,
		existingAccounts = [],
		initialItem = null,
		reconnectItem = null,
		isTrialMode = false,
		onClose,
		onLinked,
		onReconnected
	}: Props = $props();

	let dialogEl = $state<HTMLDialogElement | null>(null);
	let step = $state<'launch' | 'pick' | 'preview'>('launch');
	let busy = $state(false);
	let statusText = $state<string | null>(null);
	let errorMsg = $state<string | null>(null);
	let errorDetail = $state<string | null>(null);
	let activeItem = $state<PlaidItemView | null>(null);
	let rows = $state<SelectablePlaidAccount[]>([]);
	let launchedForOpen = $state(false);
	let plaidLinkActive = $state(false);
	let previewLoading = $state(false);
	let previewError = $state<string | null>(null);
	let previewResult = $state<FeedMigrationPreviewResult | null>(null);
	let cutoverOverride = $state('');

	let activeItemAccountIds = $derived(
		new Set((activeItem?.accounts ?? []).map((pa) => pa.budget_account_id).filter(Boolean))
	);
	let unlinkedManualAccounts = $derived(
		existingAccounts.filter(
			(a) => (!a.externalAccountId && !a.plaidAccountId) || activeItemAccountIds.has(a.id)
		)
	);
	let simplefinLinkedAccounts = $derived(
		existingAccounts.filter((a) => Boolean(a.externalAccountId) && !a.plaidAccountId)
	);
	let otherPlaidLinkedAccounts = $derived(
		existingAccounts.filter((a) => Boolean(a.plaidAccountId) && !activeItemAccountIds.has(a.id))
	);
	let selectedCount = $derived(rows.filter((r) => r.selected).length);

	function isReplacingFeed(budgetAccountId: string): boolean {
		if (!budgetAccountId) return false;
		const ex = existingAccounts.find((a) => a.id === budgetAccountId);
		if (!ex) return false;
		return Boolean(
			ex.externalAccountId || (ex.plaidAccountId && !activeItemAccountIds.has(ex.id))
		);
	}

	function handleBudgetAccountSelect(row: SelectablePlaidAccount, newBudgetId: string) {
		row.budgetAccountId = newBudgetId;
		if (!newBudgetId) return;
		const ex = existingAccounts.find((a) => a.id === newBudgetId);
		if (ex) {
			row.name = ex.name;
			row.type = ex.type;
			row.cardMode = ex.cardMode;
		}
	}

	function buildPickerRows(item: PlaidItemView, accts: PlaidAccountView[]): SelectablePlaidAccount[] {
		return accts.map((pa) => {
			const linkedExisting = pa.budget_account_id
				? existingAccounts.find((a) => a.id === pa.budget_account_id)
				: undefined;
			return {
				plaidAccountId: pa.plaid_account_id,
				selected: true,
				budgetAccountId: pa.budget_account_id ?? '',
				name: linkedExisting?.name ?? (pa.mask ? `${pa.name} (${pa.mask})` : pa.name),
				type: linkedExisting?.type ?? pa.suggested_type ?? 'checking',
				cardMode: linkedExisting?.cardMode ?? 'PAY_IN_FULL',
				mask: pa.mask ?? null,
				currentBalance: pa.current_balance ?? null,
				alreadyLinked: Boolean(pa.budget_account_id)
			};
		});
	}

	function resetState() {
		step = 'launch';
		busy = false;
		statusText = null;
		errorMsg = null;
		errorDetail = null;
		activeItem = null;
		rows = [];
		launchedForOpen = false;
		plaidLinkActive = false;
		previewLoading = false;
		previewError = null;
		previewResult = null;
		cutoverOverride = '';
	}

	function formatPlaidErrorDetail(err: unknown): string | null {
		if (!(err instanceof PlaidLinkExitError)) return null;
		const parts: string[] = [];
		if (err.errorCode) parts.push(`Code: ${err.errorCode}`);
		if (err.status) parts.push(`Stage: ${err.status}`);
		if (err.linkSessionId) parts.push(`Session: ${err.linkSessionId}`);
		return parts.length > 0 ? parts.join(' • ') : null;
	}

	const linkDiagnostics = {
		onEvent: (eventName: string, metadata: PlaidLinkOnEventMetadata) => {
			void logPlaidLinkEvent({
				event_type: 'EVENT',
				event_name: eventName,
				link_session_id: metadata.link_session_id,
				status: metadata.exit_status ?? metadata.view_name,
				institution_id: metadata.institution_id,
				institution_name: metadata.institution_name,
				error_type: metadata.error_type,
				error_code: metadata.error_code,
				error_message: metadata.error_message,
				mfa_type: metadata.mfa_type,
				request_id: metadata.request_id
			}).catch(() => {});
		},
		onExit: (err: PlaidLinkOnExitError | null, metadata?: PlaidLinkOnExitMetadata) => {
			void logPlaidLinkEvent({
				event_type: 'EXIT',
				link_session_id: metadata?.link_session_id,
				status: metadata?.status,
				institution_id: metadata?.institution?.institution_id,
				institution_name: metadata?.institution?.name,
				error_type: err?.error_type,
				error_code: err?.error_code,
				error_message: err?.error_message,
				display_message: err?.display_message ?? undefined,
				request_id: metadata?.request_id
			}).catch(() => {});
		}
	};

	function suspendDialogForPlaid() {
		// Exit the browser Top Layer before launching Plaid Link; otherwise <dialog>.showModal()
		// and its ::backdrop sit above Plaid's fullscreen iframe and block all input.
		plaidLinkActive = true;
		if (dialogEl?.open) {
			dialogEl.close();
		}
	}

	function resumeDialogAfterPlaid() {
		plaidLinkActive = false;
		if (open && dialogEl && !dialogEl.open) {
			dialogEl.showModal();
		}
	}

	function finishDismissAfterPlaid() {
		plaidLinkActive = false;
		if (dialogEl?.open) {
			dialogEl.close();
		} else {
			resetState();
			onClose();
		}
	}

	$effect(() => {
		if (!dialogEl) return;
		if (open) {
			if (!plaidLinkActive && !dialogEl.open) {
				dialogEl.showModal();
			}
			if (!launchedForOpen) {
				launchedForOpen = true;
				if (reconnectItem) {
					void runReconnectFlow(reconnectItem);
				} else if (initialItem) {
					activeItem = initialItem;
					rows = buildPickerRows(initialItem, initialItem.accounts);
					step = 'pick';
				} else {
					void runNewLinkFlow();
				}
			}
		} else {
			plaidLinkActive = false;
			if (dialogEl.open) {
				dialogEl.close();
			}
		}
	});

	async function runNewLinkFlow() {
		busy = true;
		errorMsg = null;
		errorDetail = null;
		statusText = 'Creating secure Plaid Link session...';
		try {
			const { link_token } = await createPlaidLinkToken();
			statusText = 'Complete institution sign-in in the Plaid Link window...';
			suspendDialogForPlaid();
			const result = await openPlaidLinkSession(link_token, linkDiagnostics);
			if (!result) {
				// User closed Plaid Link without completing.
				finishDismissAfterPlaid();
				return;
			}
			resumeDialogAfterPlaid();
			statusText = 'Exchanging token & discovering accounts...';
			const exchanged = await exchangePlaidPublicToken({
				public_token: result.publicToken,
				institution_id: result.metadata.institution?.institution_id || 'ins_unknown',
				institution_name: result.metadata.institution?.name || 'Connected Institution'
			});
			activeItem = exchanged.item;
			rows = buildPickerRows(exchanged.item, exchanged.accounts);
			step = 'pick';
			statusText = null;
		} catch (err) {
			resumeDialogAfterPlaid();
			errorMsg = err instanceof Error ? err.message : 'Failed to connect via Plaid';
			errorDetail = formatPlaidErrorDetail(err);
			statusText = null;
		} finally {
			plaidLinkActive = false;
			busy = false;
		}
	}

	async function runReconnectFlow(item: PlaidItemView) {
		busy = true;
		errorMsg = null;
		errorDetail = null;
		statusText = `Starting Plaid Update Mode for ${item.institution_name}...`;
		try {
			const { link_token } = await createPlaidLinkToken(item.id);
			statusText = 'Complete re-authentication in the Plaid Link window...';
			suspendDialogForPlaid();
			const result = await openPlaidLinkSession(link_token, linkDiagnostics);
			if (!result) {
				finishDismissAfterPlaid();
				return;
			}
			resumeDialogAfterPlaid();
			statusText = 'Restoring sync...';
			const res = await markPlaidItemReconnected(item.id);
			onReconnected?.(res.workflow_id);
			dialogEl?.close();
		} catch (err) {
			resumeDialogAfterPlaid();
			errorMsg = err instanceof Error ? err.message : 'Failed to reconnect Plaid item';
			errorDetail = formatPlaidErrorDetail(err);
			statusText = null;
		} finally {
			plaidLinkActive = false;
			busy = false;
		}
	}

	async function handleRunPreview() {
		if (!activeItem) return;
		const chosen = rows.filter((r) => r.selected);
		if (chosen.length === 0) return;

		step = 'preview';
		previewLoading = true;
		previewError = null;
		try {
			previewResult = await runFeedMigrationPreview({
				target_provider: 'plaid',
				plaid_item_id: activeItem.id,
				cutover_date: cutoverOverride || undefined,
				mappings: chosen.map((r) => ({
					source_account_id: r.plaidAccountId,
					budget_account_id: r.budgetAccountId ? r.budgetAccountId : undefined,
					account_name: r.name.trim() || undefined,
					account_type: r.type
				}))
			});
		} catch (err) {
			previewError = err instanceof Error ? err.message : 'Failed to run migration preview';
		} finally {
			previewLoading = false;
		}
	}

	async function handleLinkSelected() {
		if (!activeItem) return;
		const chosen = rows.filter((r) => r.selected);
		if (chosen.length === 0) return;

		const anyReplacing = chosen.some((r) => isReplacingFeed(r.budgetAccountId));
		const trimmedCutover = cutoverOverride.trim();

		busy = true;
		errorMsg = null;
		statusText = 'Linking accounts & starting initial sync...';
		try {
			const payload: LinkPlaidAccountMapping[] = chosen.map((r) => ({
				plaid_account_id: r.plaidAccountId,
				budget_account_id: r.budgetAccountId ? r.budgetAccountId : undefined,
				name: r.name.trim() || 'Plaid Account',
				type: r.type,
				card_mode: r.type === 'credit_card' ? r.cardMode : undefined
			}));
			const res =
				anyReplacing || trimmedCutover
					? await linkPlaidAccounts(activeItem.id, payload, {
							replace_existing_feed: anyReplacing || undefined,
							cutover_date: trimmedCutover || undefined
						})
					: await linkPlaidAccounts(activeItem.id, payload);
			onLinked(payload.length, res.workflow_id);
			dialogEl?.close();
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to link Plaid accounts';
			statusText = null;
		} finally {
			busy = false;
		}
	}

	function handleNativeClose() {
		if (plaidLinkActive || dialogEl?.open) {
			return;
		}
		resetState();
		onClose();
	}

	function handleCancel(e: Event) {
		if (busy) e.preventDefault();
	}
</script>

<dialog
	bind:this={dialogEl}
	onclose={handleNativeClose}
	oncancel={handleCancel}
	data-testid="plaid-setup-modal"
	aria-labelledby="plaid-setup-title"
	class="m-auto rounded-2xl border border-border bg-surface text-ink-primary p-4 sm:p-6 shadow-2xl w-[calc(100%-1.5rem)] max-w-2xl max-h-[90dvh] overflow-y-auto backdrop:bg-black/50"
>
	<div class="flex items-start justify-between gap-4">
		<div>
			<h2 id="plaid-setup-title" class="text-base font-bold text-ink-primary">
				{#if reconnectItem}
					Reconnect {reconnectItem.institution_name}
				{:else if activeItem}
					Link Accounts from {activeItem.institution_name}
				{:else}
					Connect Bank or Venmo via Plaid
				{/if}
			</h2>
			<p class="text-xs text-ink-secondary mt-0.5">
				{#if step === 'preview'}
					Review the dry-run migration summary before committing any link or feed changes.
				{:else if step === 'pick'}
					Choose which Plaid accounts to create, link to manual accounts, or migrate from SimpleFIN.
				{:else}
					Authenticate securely with Plaid Link. Update Mode reuses your existing connection slot.
				{/if}
			</p>
			{#if isTrialMode && !reconnectItem}
				<p data-testid="plaid-trial-notice" class="text-[11px] text-amber-400 mt-1">
					Trial mode active: connecting an institution in Plaid Link uses a global trial slot at token exchange, even if you cancel after Dry-Run Preview.
				</p>
			{/if}
		</div>
		<button
			type="button"
			disabled={busy}
			onclick={() => dialogEl?.close()}
			class="rounded-lg px-2 py-1 text-xs text-ink-secondary hover:bg-surface-hover disabled:opacity-40"
		>
			✕
		</button>
	</div>

	{#if errorMsg}
		<div
			data-testid="plaid-setup-error"
			role="alert"
			class="mt-4 rounded-lg border border-status-danger/40 bg-status-danger-bg px-3.5 py-2.5 text-xs text-status-danger font-medium space-y-1"
		>
			<p>{errorMsg}</p>
			{#if errorDetail}
				<p class="text-[11px] font-mono opacity-85">{errorDetail}</p>
			{/if}
		</div>
	{/if}

	{#if statusText}
		<div class="mt-4 rounded-lg border border-border bg-subtle px-3.5 py-3 text-xs text-ink-secondary flex items-center gap-2">
			<span class="inline-block w-3.5 h-3.5 border-2 border-border border-t-accent-pop rounded-full animate-spin"></span>
			<span>{statusText}</span>
		</div>
	{/if}

	{#if step === 'launch'}
		<div class="mt-5 flex items-center justify-end gap-2">
			{#if errorMsg}
				<button
					type="button"
					disabled={busy}
					onclick={() => (reconnectItem ? void runReconnectFlow(reconnectItem) : void runNewLinkFlow())}
					class="rounded-lg bg-accent-primary text-accent-primary-text px-4 py-2 text-xs font-semibold hover:opacity-90"
				>
					Retry Plaid Link
				</button>
			{/if}
			<button
				type="button"
				disabled={busy}
				onclick={() => dialogEl?.close()}
				class="rounded-lg border border-border px-3 py-2 text-xs font-medium text-ink-secondary hover:bg-surface-hover disabled:opacity-40"
			>
				Close
			</button>
		</div>
	{:else if step === 'pick'}
		<div class="mt-4 space-y-3 max-h-[55vh] overflow-y-auto pr-1">
			{#if rows.length === 0}
				<p class="text-xs text-ink-secondary py-4 text-center">
					No accounts were returned for this institution yet.
				</p>
			{:else}
				{#each rows as row (row.plaidAccountId)}
					<div
						data-testid="plaid-picker-row-{row.plaidAccountId}"
						class="rounded-xl border border-border bg-subtle p-3.5 space-y-2.5"
					>
						<div class="flex items-center justify-between gap-3">
							<label class="inline-flex items-center gap-2 text-xs font-semibold text-ink-primary cursor-pointer">
								<input
									type="checkbox"
									bind:checked={row.selected}
									class="rounded border-border"
								/>
								<span>{row.name}</span>
								{#if row.alreadyLinked}
									<span class="rounded-full bg-accent-tint text-accent-pop px-2 py-0.5 text-[10px]">
										Linked
									</span>
								{/if}
							</label>
							{#if row.currentBalance !== null}
								<span class="text-xs font-mono text-ink-secondary">
									${row.currentBalance}
								</span>
							{/if}
						</div>

						{#if row.selected}
							<div class="grid grid-cols-1 sm:grid-cols-3 gap-2.5 pt-1">
								<div>
									<label class="block text-[11px] text-ink-secondary mb-1">
										Budget Account Mapping
										<select
											value={row.budgetAccountId}
											onchange={(e) =>
												handleBudgetAccountSelect(row, (e.currentTarget as HTMLSelectElement).value)}
											data-testid="plaid-budget-select-{row.plaidAccountId}"
											class="mt-1 w-full rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs text-ink-primary"
										>
											<option value="">+ Create new account</option>
											{#if unlinkedManualAccounts.length > 0}
												<optgroup label="Manual / Current Accounts">
													{#each unlinkedManualAccounts as existing (existing.id)}
														<option value={existing.id}>Map to: {existing.name}</option>
													{/each}
												</optgroup>
											{/if}
											{#if simplefinLinkedAccounts.length > 0}
												<optgroup label="Migrate from SimpleFIN">
													{#each simplefinLinkedAccounts as existing (existing.id)}
														<option value={existing.id}>Migrate from SimpleFIN: {existing.name}</option>
													{/each}
												</optgroup>
											{/if}
											{#if otherPlaidLinkedAccounts.length > 0}
												<optgroup label="Switch from Another Plaid Link">
													{#each otherPlaidLinkedAccounts as existing (existing.id)}
														<option value={existing.id}>Switch from Plaid: {existing.name}</option>
													{/each}
												</optgroup>
											{/if}
										</select>
									</label>
									{#if isReplacingFeed(row.budgetAccountId)}
										<p class="mt-1 text-[10px] text-amber-400">
											Replaces existing feed link and deduplicates overlap from cutover date.
										</p>
									{/if}
								</div>
								<div>
									<label class="block text-[11px] text-ink-secondary mb-1">
										Account Name
										<input
											type="text"
											bind:value={row.name}
											class="mt-1 w-full rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs text-ink-primary"
										/>
									</label>
								</div>
								<div>
									<label class="block text-[11px] text-ink-secondary mb-1">
										Account Type
										<select
											bind:value={row.type}
											class="mt-1 w-full rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs text-ink-primary"
										>
											<option value="checking">Checking / Wallet</option>
											<option value="savings">Savings</option>
											<option value="cash">Cash</option>
											<option value="credit_card">Credit Card</option>
											<option value="investment">Investment (Tracked)</option>
											<option value="crypto">Crypto (Tracked)</option>
											<option value="loan">Loan (Tracked)</option>
										</select>
									</label>
								</div>
							</div>
						{/if}
					</div>
				{/each}
			{/if}
		</div>

		<div class="mt-5 flex flex-wrap items-center justify-end gap-2">
			<button
				type="button"
				disabled={busy}
				onclick={() => dialogEl?.close()}
				class="rounded-lg border border-border px-3 py-2 text-xs font-medium text-ink-secondary hover:bg-surface-hover disabled:opacity-40"
			>
				Skip for Now
			</button>
			<button
				type="button"
				disabled={busy || selectedCount === 0}
				onclick={() => void handleRunPreview()}
				data-testid="plaid-dry-run-btn"
				class="rounded-lg border border-accent-pop/40 bg-accent-tint text-accent-pop px-3.5 py-2 text-xs font-semibold hover:opacity-90 disabled:opacity-40"
			>
				Dry-Run Preview
			</button>
			<button
				type="button"
				disabled={busy || selectedCount === 0}
				onclick={() => void handleLinkSelected()}
				data-testid="plaid-link-submit-btn"
				class="rounded-lg bg-accent-primary text-accent-primary-text px-4 py-2 text-xs font-semibold hover:opacity-90 disabled:opacity-40"
			>
				{busy ? 'Linking...' : `Link ${selectedCount} Account${selectedCount === 1 ? '' : 's'} & Sync`}
			</button>
		</div>
	{:else if step === 'preview'}
		<div class="mt-4">
			<MigrationPreviewPanel
				preview={previewResult}
				loading={previewLoading}
				error={previewError}
				{cutoverOverride}
				onCutoverChange={(v) => (cutoverOverride = v)}
				onRerunPreview={() => void handleRunPreview()}
				onConfirmCommit={() => void handleLinkSelected()}
				onCancel={() => {
					step = 'pick';
					previewError = null;
				}}
				commitLabel={`Commit & Link ${selectedCount} Account${selectedCount === 1 ? '' : 's'}`}
				committing={busy}
			/>
		</div>
	{/if}
</dialog>

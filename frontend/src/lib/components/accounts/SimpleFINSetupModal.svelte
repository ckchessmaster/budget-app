<script lang="ts">
	import { onMount } from 'svelte';
	import {
		claimSimpleFINToken,
		discoverSimpleFINAccounts,
		linkSimpleFINAccounts,
		type LinkAccountMapping,
		type SimpleFINDiscoveredAccount
	} from '$lib/api/simplefin';
	import {
		runFeedMigrationPreview,
		type FeedMigrationPreviewResult
	} from '$lib/api/migration';
	import {
		SIMPLEFIN_BRIDGE_HOME_URL,
		SIMPLEFIN_CREATE_TOKEN_URL,
		SIMPLEFIN_MY_ACCOUNT_URL,
		formatSimpleFINClaimError,
		validateSimpleFINSetupToken
	} from '$lib/simplefin/setup';
	import { demo } from '$lib/stores/demo.svelte';
	import type { AccountItem } from '$lib/types/transaction';
	import MigrationPreviewPanel from './MigrationPreviewPanel.svelte';

	interface SelectableAccountMapping extends Omit<LinkAccountMapping, 'type'> {
		type: LinkAccountMapping['type'] | '';
		budgetAccountId: string;
		selected: boolean;
		alreadyLinked: boolean;
	}

	interface Props {
		open: boolean;
		onClose: () => void;
		onLinked: (linkedCount?: number) => void;
		existingAccounts?: AccountItem[];
		isDemoMode?: boolean;
		isConnected?: boolean;
		linkedExternalIds?: string[];
		autoDiscover?: boolean;
		onExitDemoMode?: () => Promise<void>;
		onTriggerSync?: () => Promise<unknown> | void;
	}

	let {
		open,
		onClose,
		onLinked,
		existingAccounts = [],
		isDemoMode,
		isConnected,
		linkedExternalIds = [],
		autoDiscover = false,
		onExitDemoMode,
		onTriggerSync
	}: Props = $props();

	let dialogEl = $state<HTMLDialogElement | null>(null);
	let tokenInputEl = $state<HTMLTextAreaElement | null>(null);

	let step = $state<1 | 2 | 3>(1);
	let setupToken = $state('');
	let tokenTouched = $state(false);
	let submitAttempted = $state(false);
	let clipboardHint = $state<string | null>(null);
	let discovered = $state<SimpleFINDiscoveredAccount[]>([]);
	let mappings = $state<SelectableAccountMapping[]>([]);
	let claimWarnings = $state<string[]>([]);
	let loadingMode = $state<'idle' | 'discover' | 'claim' | 'link'>('idle');
	let loading = $derived(loadingMode !== 'idle');
	let exitingDemo = $state(false);
	let autoDiscoverTriggered = $state(false);
	let errorMsg = $state<string | null>(null);
	// The claim is a Temporal workflow now, so it can sit in RETRYING while the bank
	// catches up. Surfacing that beats a silent spinner the user assumes is broken.
	let progressMsg = $state<string | null>(null);
	let previewLoading = $state(false);
	let previewError = $state<string | null>(null);
	let previewResult = $state<FeedMigrationPreviewResult | null>(null);
	let cutoverOverride = $state('');

	let unlinkedExistingAccounts = $derived(
		existingAccounts.filter((a) => !a.externalAccountId && !a.plaidAccountId)
	);
	let plaidLinkedExistingAccounts = $derived(
		existingAccounts.filter((a) => Boolean(a.plaidAccountId))
	);
	let otherSimplefinAccounts = $derived(
		existingAccounts.filter((a) => Boolean(a.externalAccountId) && !a.plaidAccountId)
	);

	let isDemo = $derived(isDemoMode ?? demo.isDemo);
	let isReconnect = $derived(
		isConnected ?? (demo.simplefin.connected && !demo.simplefin.is_demo_bridge)
	);
	let isBusy = $derived(loading || exitingDemo);
	let canPaste = $derived(
		typeof navigator !== 'undefined' && typeof navigator.clipboard?.readText === 'function'
	);

	let validation = $derived(validateSimpleFINSetupToken(setupToken));
	let showValidationError = $derived((tokenTouched || submitAttempted) && !validation.valid);
	let newMappings = $derived(mappings.filter((m) => !m.alreadyLinked));
	let alreadyLinkedMappings = $derived(mappings.filter((m) => m.alreadyLinked));
	let selectedCount = $derived(newMappings.filter((m) => m.selected).length);
	let hasMissingType = $derived(newMappings.some((m) => m.selected && !m.type));
	let allSelected = $derived(newMappings.length > 0 && selectedCount === newMappings.length);

	function reset() {
		step = 1;
		setupToken = '';
		tokenTouched = false;
		submitAttempted = false;
		clipboardHint = null;
		discovered = [];
		mappings = [];
		claimWarnings = [];
		errorMsg = null;
		progressMsg = null;
		loadingMode = 'idle';
		exitingDemo = false;
		autoDiscoverTriggered = false;
		previewLoading = false;
		previewError = null;
		previewResult = null;
		cutoverOverride = '';
	}

	$effect(() => {
		if (!dialogEl) return;
		if (open) {
			if (!dialogEl.open) {
				dialogEl.showModal();
			}
			if (autoDiscover && isReconnect && !isDemo && !autoDiscoverTriggered && step === 1 && !loading) {
				autoDiscoverTriggered = true;
				void handleDiscoverExisting();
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
			pressedOutside = el.open && !isBusy && isOutside(e);
		};
		const onUp = (e: PointerEvent) => {
			if (pressedOutside && el.open && !isBusy && isOutside(e)) {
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
		reset();
		onClose();
	}

	function handleCancel(e: Event) {
		if (isBusy) {
			e.preventDefault();
		}
	}

	function requestClose() {
		if (isBusy) return;
		dialogEl?.close();
	}

	async function handleExitDemoMode() {
		exitingDemo = true;
		errorMsg = null;
		try {
			await (onExitDemoMode ? onExitDemoMode() : demo.toggleDemo(false));
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to exit Demo Mode.';
		} finally {
			exitingDemo = false;
		}
	}

	async function handlePasteFromClipboard() {
		clipboardHint = null;
		errorMsg = null;
		try {
			const text = await navigator.clipboard.readText();
			if (!text.trim()) {
				clipboardHint =
					'Your clipboard is empty. Copy the Setup Token from SimpleFIN Bridge first.';
				return;
			}
			setupToken = text;
			tokenTouched = true;
		} catch {
			clipboardHint =
				'Clipboard access was blocked. Click the box below and press Ctrl+V (or Cmd+V) to paste.';
			tokenInputEl?.focus();
		}
	}

	function applyDiscoveredAccounts(
		accounts: SimpleFINDiscoveredAccount[],
		warningsFromWorkflow: string[]
	) {
		progressMsg = null;
		claimWarnings = warningsFromWorkflow;
		discovered = accounts;
		const linkedSet = new Set(linkedExternalIds ?? []);
		const mapped: SelectableAccountMapping[] = accounts.map((a) => {
			const alreadyLinked = linkedSet.has(a.id);
			return {
				external_account_id: a.id,
				name: a.name,
				type: '',
				card_mode: 'PAY_IN_FULL',
				balance: a.balance,
				budgetAccountId: '',
				alreadyLinked,
				selected: !alreadyLinked
			};
		});
		mappings = [
			...mapped.filter((m) => !m.alreadyLinked),
			...mapped.filter((m) => m.alreadyLinked)
		];
		step = 2;
	}

	async function handleDiscoverExisting() {
		errorMsg = null;
		clipboardHint = null;
		loadingMode = 'discover';
		claimWarnings = [];
		progressMsg = 'Fetching accounts from your existing SimpleFIN connection...';
		try {
			let warningsFromWorkflow: string[] = [];
			const accounts = await discoverSimpleFINAccounts((status) => {
				if (status.status === 'RETRYING') {
					const attempt = status.attempt ?? 2;
					progressMsg = status.last_error
						? `Bank is slow or rate limited — retrying (attempt ${attempt}): ${status.last_error}`
						: `Bank is slow or rate limited — retrying (attempt ${attempt})...`;
				} else if (status.status === 'COMPLETED') {
					warningsFromWorkflow = status.result?.warnings ?? [];
				} else {
					progressMsg = 'Fetching accounts from your existing SimpleFIN connection...';
				}
			});
			applyDiscoveredAccounts(accounts, warningsFromWorkflow);
		} catch (err) {
			progressMsg = null;
			errorMsg = formatSimpleFINClaimError(
				err instanceof Error ? err.message : 'Failed to fetch accounts',
				'discover'
			);
		} finally {
			loadingMode = 'idle';
		}
	}

	async function handleClaim(e: SubmitEvent) {
		e.preventDefault();
		submitAttempted = true;
		tokenTouched = true;
		errorMsg = null;
		clipboardHint = null;

		const result = validateSimpleFINSetupToken(setupToken);
		if (!result.valid) {
			tokenInputEl?.focus();
			return;
		}

		loadingMode = 'claim';
		claimWarnings = [];
		progressMsg = 'Contacting your bank...';
		try {
			let warningsFromWorkflow: string[] = [];
			const accounts = await claimSimpleFINToken(result.token, (status) => {
				if (status.status === 'RETRYING') {
					const attempt = status.attempt ?? 2;
					progressMsg = status.last_error
						? `Bank is slow or rate limited — retrying (attempt ${attempt}): ${status.last_error}`
						: `Bank is slow or rate limited — retrying (attempt ${attempt})...`;
				} else if (status.status === 'COMPLETED') {
					warningsFromWorkflow = status.result?.warnings ?? [];
				} else {
					progressMsg = 'Contacting your bank...';
				}
			});
			applyDiscoveredAccounts(accounts, warningsFromWorkflow);
		} catch (err) {
			progressMsg = null;
			errorMsg = formatSimpleFINClaimError(
				err instanceof Error ? err.message : 'Failed to claim token',
				'claim'
			);
		} finally {
			loadingMode = 'idle';
		}
	}

	function toggleSelectAll() {
		const next = !allSelected;
		for (const item of mappings) {
			if (!item.alreadyLinked) {
				item.selected = next;
			}
		}
	}

	function isReplacingFeed(budgetAccountId: string): boolean {
		if (!budgetAccountId) return false;
		const ex = existingAccounts.find((a) => a.id === budgetAccountId);
		return Boolean(ex && (ex.plaidAccountId || ex.externalAccountId));
	}

	function handleExistingAccountSelect(mapping: SelectableAccountMapping, newBudgetId: string) {
		mapping.budgetAccountId = newBudgetId;
		if (!newBudgetId) return;
		const ex = existingAccounts.find((a) => a.id === newBudgetId);
		if (ex) {
			mapping.type = ex.type;
			mapping.card_mode = ex.cardMode;
			mapping.name = ex.name;
		}
	}

	async function handleRunPreview() {
		const selected = mappings.filter((m) => !m.alreadyLinked && m.selected);
		if (selected.length === 0 || selected.some((m) => !m.type)) return;

		step = 3;
		previewLoading = true;
		previewError = null;
		try {
			previewResult = await runFeedMigrationPreview({
				target_provider: 'simplefin',
				cutover_date: cutoverOverride || undefined,
				mappings: selected.map((m) => ({
					source_account_id: m.external_account_id,
					budget_account_id: m.budgetAccountId ? m.budgetAccountId : undefined,
					account_name: m.name,
					account_type: m.type
				}))
			});
		} catch (err) {
			previewError = err instanceof Error ? err.message : 'Failed to run migration preview';
		} finally {
			previewLoading = false;
		}
	}

	async function handleConfirmLink() {
		const selected = mappings.filter((m) => !m.alreadyLinked && m.selected);
		if (selected.length === 0 || selected.some((m) => !m.type)) return;
		const anyReplacing = selected.some((m) => isReplacingFeed(m.budgetAccountId));
		const trimmedCutover = cutoverOverride.trim();
		const selectedMappings: LinkAccountMapping[] = selected.map(
			({ selected: _selected, alreadyLinked: _alreadyLinked, budgetAccountId, type, ...rest }) => ({
				...rest,
				...(budgetAccountId ? { budget_account_id: budgetAccountId } : {}),
				type: type as LinkAccountMapping['type']
			})
		);

		loadingMode = 'link';
		errorMsg = null;
		try {
			if (anyReplacing || trimmedCutover) {
				await linkSimpleFINAccounts(selectedMappings, {
					replace_existing_feed: anyReplacing || undefined,
					cutover_date: trimmedCutover || undefined
				});
			} else {
				await linkSimpleFINAccounts(selectedMappings);
			}
			dialogEl?.close();
			onLinked(selectedMappings.length);
			void (onTriggerSync ? onTriggerSync() : demo.triggerSyncAndPoll());
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to link accounts';
		} finally {
			loadingMode = 'idle';
		}
	}

	function handleFinishEmptyDiscovery() {
		onLinked(0);
		dialogEl?.close();
	}
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
{#snippet tokenGuideAndForm()}
	{#if isReconnect}
		<div class="flex items-center justify-between gap-2 text-xs text-ink-secondary bg-subtle/50 border border-border rounded-lg px-3 py-2">
			<span>Need a fresh single-use token?</span>
			<a
				href={SIMPLEFIN_CREATE_TOKEN_URL}
				target="_blank"
				rel="noopener noreferrer"
				data-testid="reconnect-simplefin-create"
				class="font-medium text-accent-pop hover:underline shrink-0"
			>
				Create new token on SimpleFIN ↗
			</a>
		</div>
	{/if}

	<details
		open={!isReconnect}
		data-testid="simplefin-guide"
		class="rounded-xl border border-border bg-subtle/70 p-3.5 space-y-2.5"
	>
		<summary class="cursor-pointer select-none text-xs font-semibold text-ink-primary">
			{isReconnect
				? 'Need a new setup token? View setup steps'
				: 'How to get your SimpleFIN Setup Token'}
		</summary>

		<ol class="list-decimal list-inside space-y-1.5 text-xs text-ink-secondary pt-1">
			<li>
				<strong class="text-ink-primary">Open SimpleFIN Bridge</strong> and sign in — or create
				an account and link your banks under <strong class="text-ink-primary">Financial Institutions</strong>.
			</li>
			<li>
				Go to <strong class="text-ink-primary">Apps → New Connection</strong>, give it a name
				(like <span class="italic">Kingdon Finance</span>), and click
				<strong class="text-ink-primary">Create Setup Token</strong>.
			</li>
			<li>
				<strong class="text-ink-primary">Copy the single-use Setup Token</strong> and paste it
				below.
			</li>
		</ol>

		<div class="flex flex-wrap items-center gap-2 pt-1">
			<a
				href={SIMPLEFIN_CREATE_TOKEN_URL}
				target="_blank"
				rel="noopener noreferrer"
				data-testid="open-simplefin-create"
				class="inline-flex items-center gap-1 px-3 py-1.5 rounded-md text-xs font-medium bg-accent-primary hover:opacity-90 text-accent-primary-text transition-opacity"
			>
				Create Setup Token on SimpleFIN ↗
			</a>
			<a
				href={SIMPLEFIN_BRIDGE_HOME_URL}
				target="_blank"
				rel="noopener noreferrer"
				data-testid="open-simplefin-home"
				class="text-xs font-medium text-accent-pop hover:underline px-1 py-1"
			>
				New to SimpleFIN? Sign up &amp; link banks ↗
			</a>
		</div>
	</details>

	<form onsubmit={handleClaim} novalidate class="space-y-3">
		<div>
			<div class="flex items-center justify-between gap-2 mb-1">
				<label for="sf-token" class="block text-xs font-medium text-ink-primary">
					SimpleFIN Setup Token
				</label>
				{#if canPaste}
					<button
						type="button"
						onclick={() => void handlePasteFromClipboard()}
						disabled={isBusy}
						data-testid="paste-token-btn"
						class="px-2 py-0.5 text-[11px] font-medium rounded border border-border bg-subtle hover:bg-surface-hover text-ink-secondary hover:text-ink-primary transition-colors"
					>
						Paste
					</button>
				{/if}
			</div>
			<p id="sf-token-hint" class="text-[11px] text-ink-muted mb-1.5">
				Single-use base64 token from SimpleFIN Bridge. Your access URL is encrypted with
				AES-256-GCM before storage.
			</p>
			<!-- svelte-ignore a11y_autofocus -->
			<textarea
				id="sf-token"
				bind:this={tokenInputEl}
				bind:value={setupToken}
				autofocus={!isReconnect}
				rows="3"
				spellcheck="false"
				autocomplete="off"
				aria-invalid={showValidationError ? 'true' : 'false'}
				aria-describedby={showValidationError
					? 'sf-token-hint sf-token-error'
					: 'sf-token-hint'}
				onblur={() => {
					if (setupToken.trim()) tokenTouched = true;
				}}
				onpaste={() => {
					tokenTouched = true;
					clipboardHint = null;
				}}
				oninput={() => {
					errorMsg = null;
					clipboardHint = null;
				}}
				placeholder="Paste your base64 SimpleFIN setup token..."
				class="w-full bg-canvas border rounded-md px-3 py-2 text-xs font-mono text-ink-primary placeholder:text-ink-muted focus:outline-none {showValidationError
					? 'border-status-danger focus:border-status-danger'
					: validation.valid
						? 'border-status-good focus:border-status-good'
						: 'border-border focus:border-accent-pop'}"
			></textarea>

			{#if showValidationError && !validation.valid}
				<p
					id="sf-token-error"
					data-testid="sf-token-error"
					class="text-[11px] text-status-danger mt-1"
				>
					{validation.message}
				</p>
			{:else if validation.valid}
				<p data-testid="token-valid-indicator" class="text-[11px] text-status-good mt-1">
					Valid setup token format — ready to claim.
				</p>
			{/if}

			{#if clipboardHint}
				<p class="text-[11px] text-ink-secondary mt-1">{clipboardHint}</p>
			{/if}
		</div>

		<div class="flex justify-end gap-2 pt-1">
			{#if !isReconnect}
				<button
					type="button"
					onclick={requestClose}
					disabled={isBusy}
					class="px-3 py-1.5 text-xs border border-border bg-subtle text-ink-secondary hover:bg-surface-hover hover:text-ink-primary rounded-md transition-colors"
				>
					Cancel
				</button>
			{/if}
			<button
				type="submit"
				disabled={loading || !setupToken.trim()}
				data-testid="claim-token-btn"
				class="px-4 py-1.5 text-xs font-medium bg-accent-primary hover:opacity-90 disabled:opacity-50 text-accent-primary-text rounded-md transition-opacity"
			>
				{loadingMode === 'claim' ? 'Claiming...' : 'Claim & Discover Accounts'}
			</button>
		</div>
	</form>
{/snippet}

<dialog
	bind:this={dialogEl}
	aria-labelledby="simplefin-modal-title"
	closedby="any"
	onclose={handleNativeClose}
	oncancel={handleCancel}
	class="m-auto w-full max-w-lg rounded-2xl border border-border bg-surface p-0 text-ink-primary shadow-2xl max-h-[90dvh] overflow-y-auto"
>
	<div class="p-5 space-y-4">
		<div class="flex items-center justify-between gap-3">
			<div class="flex items-center gap-2 min-w-0">
				<h1 id="simplefin-modal-title" class="text-base font-semibold text-ink-primary truncate">
					{#if isDemo}
						SimpleFIN Bank Sync
					{:else if step === 1}
						{isReconnect ? 'Manage SimpleFIN Bridge' : 'Connect SimpleFIN Bridge'}
					{:else if step === 2}
						Map Discovered Accounts
					{:else}
						Migration Dry-Run Preview
					{/if}
				</h1>
				{#if !isDemo}
					<span class="shrink-0 text-[11px] font-medium px-2 py-0.5 rounded-full bg-subtle border border-border text-ink-secondary">
						Step {step === 3 ? 3 : step} of {step === 3 ? 3 : 2}
					</span>
				{/if}
			</div>
			<button
				type="button"
				onclick={requestClose}
				disabled={isBusy}
				aria-label="Close SimpleFIN modal"
				class="text-ink-muted hover:text-ink-primary hover:bg-surface-hover disabled:opacity-40 text-sm px-2 py-1 rounded-lg transition-colors"
			>
				✕
			</button>
		</div>

		{#if errorMsg}
			<div
				role="alert"
				class="bg-status-danger-bg border border-status-danger/30 text-status-danger text-xs px-3 py-2 rounded-md"
			>
				{errorMsg}
			</div>
		{/if}

		{#if progressMsg && !isDemo}
			<p
				data-testid="simplefin-progress"
				class="text-xs text-ink-secondary bg-subtle border border-border rounded-lg px-3 py-2 flex items-center gap-2"
				role="status"
			>
				<span class="inline-block w-2 h-2 rounded-full bg-accent-pop animate-pulse shrink-0"></span>
				<span>{progressMsg}</span>
			</p>
		{/if}

		{#if isDemo}
			<div
				data-testid="simplefin-demo-blocked"
				class="rounded-xl border border-accent-pop/30 bg-accent-tint p-4 space-y-2.5"
			>
				<p class="text-xs font-semibold text-ink-primary">
					Demo Mode uses the built-in SimpleFIN simulator
				</p>
				<p class="text-xs text-ink-secondary leading-relaxed">
					Connecting a real SimpleFIN Bridge token is disabled while you are in Demo Mode so real
					bank credentials stay isolated in your real workspace.
				</p>
			</div>

			<div class="flex justify-end gap-2 pt-1">
				<button
					type="button"
					onclick={requestClose}
					disabled={isBusy}
					class="px-3 py-1.5 text-xs border border-border bg-subtle text-ink-secondary hover:bg-surface-hover hover:text-ink-primary rounded-md transition-colors"
				>
					Close
				</button>
				<button
					type="button"
					onclick={() => void handleExitDemoMode()}
					disabled={isBusy}
					data-testid="exit-demo-mode-btn"
					class="px-4 py-1.5 text-xs font-medium bg-accent-primary hover:opacity-90 disabled:opacity-50 text-accent-primary-text rounded-md transition-opacity"
				>
					{exitingDemo ? 'Switching...' : 'Exit Demo Mode'}
				</button>
			</div>
		{:else if step === 1}
			{#if isReconnect}
				<div class="rounded-xl border border-accent-primary/30 bg-accent-tint/50 p-4 space-y-2.5">
					<p class="text-xs font-semibold text-ink-primary">
						Add Accounts from SimpleFIN
					</p>
					<p class="text-xs text-ink-secondary leading-relaxed">
						Linked a new bank or credit card in your SimpleFIN Bridge? Fetch it directly using your existing connection without creating a new setup token.
					</p>
					<div class="flex flex-wrap items-center gap-2 pt-0.5">
						<button
							type="button"
							onclick={() => void handleDiscoverExisting()}
							disabled={isBusy}
							data-testid="discover-existing-simplefin"
							class="px-3.5 py-2 text-xs font-semibold bg-accent-primary hover:opacity-90 text-accent-primary-text rounded-lg disabled:opacity-50 transition-opacity"
						>
							{loadingMode === 'discover' ? 'Fetching Accounts...' : 'Fetch Accounts from Existing Connection'}
						</button>
						<a
							href={SIMPLEFIN_MY_ACCOUNT_URL}
							target="_blank"
							rel="noopener noreferrer"
							class="text-xs font-medium text-accent-pop hover:underline px-1.5 py-1"
						>
							Manage banks on SimpleFIN Bridge ↗
						</a>
					</div>
				</div>

				<details
					data-testid="reconnect-token-section"
					class="rounded-xl border border-border bg-subtle/40 p-3.5 space-y-3"
				>
					<summary class="cursor-pointer select-none text-xs font-semibold text-ink-secondary hover:text-ink-primary transition-colors">
						Need to reconnect with a new setup token?
					</summary>
					<div class="space-y-3 pt-1">
						{@render tokenGuideAndForm()}
					</div>
				</details>

				<div class="flex justify-end pt-1">
					<button
						type="button"
						onclick={requestClose}
						disabled={isBusy}
						class="px-3.5 py-1.5 text-xs border border-border bg-subtle text-ink-secondary hover:bg-surface-hover hover:text-ink-primary rounded-md transition-colors"
					>
						Close
					</button>
				</div>
			{:else}
				<p class="text-xs text-ink-secondary leading-relaxed">
					SimpleFIN Bridge is a separate, read-only bank sync service (paid directly to SimpleFIN)
					that connects your banks without sharing login passwords with Kingdon Finance.
				</p>

				{@render tokenGuideAndForm()}
			{/if}
		{:else if step === 3}
			<MigrationPreviewPanel
				preview={previewResult}
				loading={previewLoading}
				error={previewError}
				{cutoverOverride}
				onCutoverChange={(v) => (cutoverOverride = v)}
				onRerunPreview={() => void handleRunPreview()}
				onConfirmCommit={() => void handleConfirmLink()}
				onCancel={() => {
					step = 2;
					previewError = null;
				}}
				commitLabel={`Commit & Link ${selectedCount} ${selectedCount === 1 ? 'Account' : 'Accounts'}`}
				committing={loadingMode === 'link'}
			/>
		{:else}
			{#if claimWarnings.length > 0}
				<div class="rounded-lg border border-status-warn/30 bg-status-warn-bg p-3 text-xs text-status-warn space-y-1">
					<p class="font-semibold">SimpleFIN reported warnings</p>
					<ul class="list-disc list-inside space-y-0.5">
						{#each claimWarnings as warning, idx (idx)}
							<li>{warning}</li>
						{/each}
					</ul>
				</div>
			{/if}

			{#if discovered.length === 0}
				<div
					data-testid="simplefin-no-accounts"
					class="rounded-xl border border-border bg-subtle p-4 space-y-2.5"
				>
					<p class="text-xs font-semibold text-ink-primary">
						Connected, but no bank accounts were found
					</p>
					<p class="text-xs text-ink-secondary leading-relaxed">
						Your SimpleFIN Bridge connection succeeded, but SimpleFIN didn't return any accounts
						yet. Link your bank under <strong class="text-ink-primary">Financial Institutions</strong>
						on SimpleFIN Bridge, then check again to import those accounts.
					</p>
					<div class="pt-1">
						<a
							href={SIMPLEFIN_MY_ACCOUNT_URL}
							target="_blank"
							rel="noopener noreferrer"
							data-testid="open-simplefin-accounts"
							class="inline-flex items-center gap-1 px-3 py-1.5 rounded-md text-xs font-medium bg-accent-primary hover:opacity-90 text-accent-primary-text transition-opacity"
						>
							Open SimpleFIN Accounts ↗
						</a>
					</div>
				</div>

				<div class="flex justify-end gap-2 pt-1">
					{#if isReconnect}
						<button
							type="button"
							onclick={() => void handleDiscoverExisting()}
							disabled={isBusy}
							class="px-3 py-1.5 text-xs border border-border bg-subtle text-ink-primary hover:bg-surface-hover rounded-md transition-colors disabled:opacity-50"
						>
							{loadingMode === 'discover' ? 'Checking...' : 'Check Again'}
						</button>
					{/if}
					<button
						type="button"
						onclick={handleFinishEmptyDiscovery}
						disabled={isBusy}
						class="px-4 py-1.5 text-xs font-medium bg-accent-primary hover:opacity-90 text-accent-primary-text rounded-md transition-opacity"
					>
						Close
					</button>
				</div>
			{:else if newMappings.length === 0}
				<div
					data-testid="simplefin-all-linked"
					class="rounded-xl border border-border bg-subtle p-4 space-y-2.5"
				>
					<p class="text-xs font-semibold text-ink-primary">
						All {alreadyLinkedMappings.length} discovered {alreadyLinkedMappings.length === 1 ? 'account is' : 'accounts are'} already linked
					</p>
					<p class="text-xs text-ink-secondary leading-relaxed">
						If you just added a new bank in SimpleFIN Bridge, it can take a few minutes to appear.
						Verify your institutions on SimpleFIN Bridge and check again.
					</p>
					<div class="pt-1">
						<a
							href={SIMPLEFIN_MY_ACCOUNT_URL}
							target="_blank"
							rel="noopener noreferrer"
							class="inline-flex items-center gap-1 px-3 py-1.5 rounded-md text-xs font-medium bg-accent-primary hover:opacity-90 text-accent-primary-text transition-opacity"
						>
							Open SimpleFIN Bridge ↗
						</a>
					</div>
				</div>

				<div class="space-y-2 max-h-56 overflow-y-auto pr-0.5">
					{#each alreadyLinkedMappings as mapping (mapping.external_account_id)}
						<div class="bg-subtle/60 border border-border rounded-lg px-3 py-2 flex items-center justify-between gap-2 opacity-75">
							<div class="flex items-center gap-2 min-w-0">
								<span class="text-xs font-medium text-ink-primary truncate">{mapping.name}</span>
								<span class="shrink-0 text-[10px] font-medium px-1.5 py-0.5 rounded bg-subtle border border-border text-ink-secondary">
									Already linked
								</span>
							</div>
							<span class="text-xs font-mono text-ink-secondary shrink-0">
								${mapping.balance ?? '0.00'}
							</span>
						</div>
					{/each}
				</div>

				<div class="flex justify-end gap-2 pt-1">
					<button
						type="button"
						onclick={() => {
							step = 1;
							errorMsg = null;
						}}
						disabled={isBusy}
						class="px-3 py-1.5 text-xs border border-border bg-subtle text-ink-secondary hover:bg-surface-hover hover:text-ink-primary rounded-md transition-colors"
					>
						Back
					</button>
					<button
						type="button"
						onclick={() => void handleDiscoverExisting()}
						disabled={isBusy}
						data-testid="check-again-btn"
						class="px-3 py-1.5 text-xs font-medium border border-border bg-subtle text-ink-primary hover:bg-surface-hover rounded-md transition-colors disabled:opacity-50"
					>
						{loadingMode === 'discover' ? 'Checking...' : 'Check Again'}
					</button>
					<button
						type="button"
						onclick={requestClose}
						disabled={isBusy}
						class="px-4 py-1.5 text-xs font-medium bg-accent-primary hover:opacity-90 text-accent-primary-text rounded-md transition-opacity"
					>
						Close
					</button>
				</div>
			{:else}
				<div class="flex items-center justify-between text-xs text-ink-secondary">
					<span>
						{selectedCount} of {newMappings.length} {alreadyLinkedMappings.length > 0 ? 'new ' : ''}accounts selected
					</span>
					{#if newMappings.length > 1}
						<button
							type="button"
							onclick={toggleSelectAll}
							data-testid="toggle-select-all"
							class="font-medium text-accent-pop hover:underline"
						>
							{allSelected ? 'Deselect all' : 'Select all'}
						</button>
					{/if}
				</div>

				<div class="space-y-3 max-h-80 overflow-y-auto pr-0.5">
					{#each newMappings as mapping, idx (mapping.external_account_id)}
						<div
							class="bg-subtle border border-border rounded-lg p-3 space-y-2 transition-opacity {mapping.selected
								? ''
								: 'opacity-60'}"
						>
							<div class="flex items-center justify-between gap-2">
								<label class="flex items-center gap-2 min-w-0 cursor-pointer">
									<input
										type="checkbox"
										bind:checked={mapping.selected}
										aria-label={`Include ${mapping.name}`}
										class="rounded border-border bg-canvas accent-accent-pop"
									/>
									<span class="text-sm font-medium text-ink-primary truncate">{mapping.name}</span>
									{#if alreadyLinkedMappings.length > 0}
										<span class="shrink-0 text-[10px] font-semibold px-1.5 py-0.5 rounded bg-accent-tint text-accent-pop border border-accent-pop/30">
											New
										</span>
									{/if}
								</label>
								<span class="text-xs font-mono text-ink-secondary shrink-0">
									${mapping.balance ?? '0.00'}
								</span>
							</div>

							{#if existingAccounts.length > 0}
								<div>
									<label class="block text-[11px] text-ink-secondary mb-1" for={`sf-budget-${idx}`}>
										Budget Account Mapping
									</label>
									<select
										id={`sf-budget-${idx}`}
										data-testid="simplefin-budget-select-{mapping.external_account_id}"
										value={mapping.budgetAccountId}
										disabled={!mapping.selected}
										onchange={(e) =>
											handleExistingAccountSelect(mapping, (e.currentTarget as HTMLSelectElement).value)}
										class="w-full bg-canvas border border-border rounded px-2 py-1 text-xs text-ink-primary focus:border-accent-pop focus:outline-none disabled:cursor-not-allowed"
									>
										<option value="">+ Create new account</option>
										{#if unlinkedExistingAccounts.length > 0}
											<optgroup label="Manual / Unlinked Accounts">
												{#each unlinkedExistingAccounts as ex (ex.id)}
													<option value={ex.id}>Map to: {ex.name}</option>
												{/each}
											</optgroup>
										{/if}
										{#if plaidLinkedExistingAccounts.length > 0}
											<optgroup label="Migrate from Plaid">
												{#each plaidLinkedExistingAccounts as ex (ex.id)}
													<option value={ex.id}>Migrate from Plaid: {ex.name}</option>
												{/each}
											</optgroup>
										{/if}
										{#if otherSimplefinAccounts.length > 0}
											<optgroup label="Switch from Another SimpleFIN Link">
												{#each otherSimplefinAccounts as ex (ex.id)}
													<option value={ex.id}>Switch from SimpleFIN: {ex.name}</option>
												{/each}
											</optgroup>
										{/if}
									</select>
									{#if isReplacingFeed(mapping.budgetAccountId)}
										<p class="mt-1 text-[10px] text-amber-400">
											Replaces existing feed link and deduplicates overlap from cutover date.
										</p>
									{/if}
								</div>
							{/if}

							<div class="grid grid-cols-2 gap-2">
								<div>
									<label class="block text-[11px] text-ink-secondary mb-1" for={`type-${idx}`}>
										Account Type
									</label>
									<select
										id={`type-${idx}`}
										bind:value={mapping.type}
										disabled={!mapping.selected}
										class="w-full bg-canvas border rounded px-2 py-1 text-xs focus:border-accent-pop focus:outline-none disabled:cursor-not-allowed {mapping.selected && !mapping.type ? 'border-amber-500/60 text-ink-muted' : 'border-border text-ink-primary'}"
									>
										<option value="" disabled>Select account type…</option>
										<option value="checking">Checking</option>
										<option value="savings">Savings</option>
										<option value="cash">Cash</option>
										<option value="credit_card">Credit Card</option>
										<option value="investment">Investment</option>
										<option value="loan">Loan</option>
									</select>
								</div>

								{#if mapping.type === 'credit_card'}
									<div>
										<label class="block text-[11px] text-ink-secondary mb-1" for={`mode-${idx}`}>
											Card Mode
										</label>
										<select
											id={`mode-${idx}`}
											bind:value={mapping.card_mode}
											disabled={!mapping.selected}
											class="w-full bg-canvas border border-border rounded px-2 py-1 text-xs text-ink-primary focus:border-accent-pop focus:outline-none disabled:cursor-not-allowed"
										>
											<option value="PAY_IN_FULL">Pay In Full</option>
											<option value="DEBT_PAYDOWN">Debt Paydown</option>
										</select>
									</div>
								{/if}
							</div>
						</div>
					{/each}

					{#if alreadyLinkedMappings.length > 0}
						<div class="pt-2 space-y-2">
							<div class="flex items-center justify-between text-[11px] text-ink-muted">
								<span class="font-semibold uppercase tracking-wider">
									Already Linked ({alreadyLinkedMappings.length})
								</span>
								<span>Already in your workspace — edit from Accounts</span>
							</div>
							{#each alreadyLinkedMappings as mapping (mapping.external_account_id)}
								<div
									data-testid="already-linked-account"
									class="bg-subtle/50 border border-border rounded-lg px-3 py-2 flex items-center justify-between gap-2 opacity-65"
								>
									<div class="flex items-center gap-2 min-w-0">
										<span class="text-xs font-medium text-ink-primary truncate">{mapping.name}</span>
										<span class="shrink-0 text-[10px] font-medium px-1.5 py-0.5 rounded bg-subtle border border-border text-ink-secondary">
											Already linked
										</span>
									</div>
									<span class="text-xs font-mono text-ink-secondary shrink-0">
										${mapping.balance ?? '0.00'}
									</span>
								</div>
							{/each}
						</div>
					{/if}
				</div>

				{#if selectedCount > 0 && hasMissingType}
					<p class="text-[11px] text-amber-400 text-right" data-testid="missing-account-type-hint">
						Select an account type for each selected account to continue.
					</p>
				{/if}

				<div class="flex flex-wrap justify-end gap-2 pt-2">
					<button
						type="button"
						onclick={() => {
							step = 1;
							errorMsg = null;
						}}
						disabled={loading}
						class="px-3 py-1.5 text-xs border border-border bg-subtle text-ink-secondary hover:bg-surface-hover hover:text-ink-primary rounded-md transition-colors"
					>
						Back
					</button>
					<button
						type="button"
						onclick={() => void handleRunPreview()}
						disabled={loading || selectedCount === 0 || hasMissingType}
						data-testid="simplefin-dry-run-btn"
						class="px-3.5 py-1.5 text-xs font-semibold border border-accent-pop/40 bg-accent-tint text-accent-pop hover:opacity-90 disabled:opacity-50 rounded-md transition-opacity"
					>
						Dry-Run Preview
					</button>
					<button
						type="button"
						onclick={() => void handleConfirmLink()}
						disabled={loading || selectedCount === 0 || hasMissingType}
						data-testid="confirm-link-btn"
						class="px-4 py-1.5 text-xs font-medium bg-accent-primary hover:opacity-90 disabled:opacity-50 text-accent-primary-text rounded-md transition-opacity"
					>
						{#if loadingMode === 'link'}
							Linking...
						{:else}
							Link {selectedCount} {selectedCount === 1 ? 'Account' : 'Accounts'}
						{/if}
					</button>
				</div>
			{/if}
		{/if}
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

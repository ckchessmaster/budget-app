<script lang="ts">
	import { fetchMonthBudget } from '$lib/api/budget';
	import {
		disconnectPrivacy,
		fetchPrivacyCards,
		fetchPrivacyStatus,
		pollPrivacyWorkflow,
		triggerPrivacySync,
		updatePrivacyCard,
		updatePrivacySettings
	} from '$lib/api/privacy';
	import CategorySearchPicker from '$lib/components/budget/CategorySearchPicker.svelte';
	import PrivacyCardDrawer from '$lib/components/settings/PrivacyCardDrawer.svelte';
	import type { CategoryBudget } from '$lib/types/budget';
	import type { PrivacyCard, PrivacyStatusResponse } from '$lib/types/privacy';
	import { demo } from '$lib/stores/demo.svelte';
	import { workspace } from '$lib/stores/workspace.svelte';

	interface Props {
		status: PrivacyStatusResponse;
		onStatusChange: (next: PrivacyStatusResponse) => void;
		onDisconnected: () => void;
		externalFeedback?: string | null;
		/** Bumped by the parent (e.g. after the post-connect initial sync finishes)
		 *  to force a cards refetch without remounting the section. */
		refreshToken?: number;
	}

	let {
		status,
		onStatusChange,
		onDisconnected,
		externalFeedback = null,
		refreshToken = 0
	}: Props = $props();

	let cards = $state<PrivacyCard[]>([]);
	let categories = $state<CategoryBudget[]>([]);
	let loading = $state(true);
	let errorMsg = $state<string | null>(null);
	let feedback = $state<string | null>(null);
	let syncing = $state(false);
	let disconnecting = $state(false);
	let showClosed = $state(false);
	let copiedWebhook = $state(false);
	let confirmDisconnect = $state(false);
	let drawerOpen = $state(false);
	let updatingCardToken = $state<string | null>(null);

	let isOwner = $derived(workspace.isOwner);
	let canEdit = $derived(workspace.canEdit);
	let bannerFeedback = $derived(feedback ?? externalFeedback);

	function currentMonthKey(): string {
		const now = new Date();
		return `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}`;
	}

	// Monotonic request id: only the latest loadCards call may write its results,
	// so a slow response for an older workspace/toggle can never overwrite newer rows.
	let loadSeq = 0;

	async function loadCards(options: { clear?: boolean } = {}) {
		const seq = ++loadSeq;
		if (options.clear) {
			cards = [];
			categories = [];
		}
		loading = true;
		errorMsg = null;
		try {
			const budgetData = await fetchMonthBudget(currentMonthKey()).catch(() => null);
			const nextCards = await fetchPrivacyCards(showClosed);
			if (seq !== loadSeq) return;
			categories = budgetData?.categories ?? [];
			cards = nextCards;
		} catch (err) {
			if (seq !== loadSeq) return;
			errorMsg = err instanceof Error ? err.message : 'Failed to load Privacy.com cards';
		} finally {
			if (seq === loadSeq) loading = false;
		}
	}

	// Cards belong to the active workspace, so a workspace switch or a demo reset
	// must drop the previous workspace's rows and transient UI state instead of
	// leaving them on screen. A bumped refreshToken re-fetches in place (used by
	// the accounts page after the post-connect initial sync completes).
	let lastLoadKey = '';
	let lastWorkspaceKey = '';
	$effect(() => {
		const workspaceKey = `${workspace.activeWorkspaceId}:${demo.dataVersion}`;
		const key = `${workspaceKey}#${refreshToken}`;
		if (key === lastLoadKey) return;
		const workspaceChanged = workspaceKey !== lastWorkspaceKey;
		lastWorkspaceKey = workspaceKey;
		lastLoadKey = key;
		if (workspaceChanged) {
			feedback = null;
			errorMsg = null;
			confirmDisconnect = false;
			showClosed = false;
			drawerOpen = false;
			copiedWebhook = false;
			syncing = false;
			disconnecting = false;
			updatingCardToken = null;
			void loadCards({ clear: true });
		} else {
			void loadCards();
		}
	});

	async function handleSyncNow() {
		syncing = true;
		errorMsg = null;
		feedback = null;
		try {
			const { workflow_id } = await triggerPrivacySync();
			await pollPrivacyWorkflow(workflow_id);
			feedback = 'Privacy.com sync completed.';
			const fresh = await fetchPrivacyStatus().catch(() => null);
			if (fresh) onStatusChange(fresh);
			await loadCards();
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Privacy.com sync failed';
		} finally {
			syncing = false;
		}
	}

	async function handleToggleShowDeclined(next: boolean) {
		if (!isOwner) return;
		errorMsg = null;
		try {
			onStatusChange(await updatePrivacySettings({ show_declined_in_catchup: next }));
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to update setting';
		}
	}

	async function handleCopyWebhook() {
		if (!status.webhook_url) return;
		try {
			await navigator.clipboard.writeText(status.webhook_url);
			copiedWebhook = true;
			setTimeout(() => (copiedWebhook = false), 2000);
		} catch {
			errorMsg = 'Could not copy webhook URL';
		}
	}

	async function handleDisconnect() {
		disconnecting = true;
		errorMsg = null;
		try {
			await disconnectPrivacy();
			confirmDisconnect = false;
			cards = [];
			onDisconnected();
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to disconnect Privacy.com';
		} finally {
			disconnecting = false;
		}
	}

	async function handleToggleShowClosed(next: boolean) {
		showClosed = next;
		await loadCards();
	}

	async function handleCardPatch(cardToken: string, patch: Parameters<typeof updatePrivacyCard>[1]) {
		updatingCardToken = cardToken;
		errorMsg = null;
		try {
			const updated = await updatePrivacyCard(cardToken, patch);
			cards = cards.map((c) => (c.card_token === cardToken ? updated : c));
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to update card';
		} finally {
			updatingCardToken = null;
		}
	}

	async function handleCardCategoryChange(card: PrivacyCard, next: string) {
		if (next === (card.category_id ?? '')) return;
		await handleCardPatch(card.card_token, next ? { category_id: next } : { clear_category: true });
	}

	function formatDollars(cents: number): string {
		return `$${(cents / 100).toFixed(0)}`;
	}
</script>

<section data-testid="privacy-connections-section" class="rounded-xl border border-border bg-surface p-5 shadow-xs">
	<div class="flex flex-wrap items-start justify-between gap-3">
		<div>
			<h2 class="text-base font-semibold text-ink-primary">Privacy.com Virtual Cards</h2>
			<p class="mt-0.5 text-xs text-ink-muted">
				Ingest virtual card charges in real time, route spend to envelopes, and auto-match
				Privacy Clearing transfers.
			</p>
		</div>
		<div class="flex items-center gap-2">
			{#if canEdit}
				<button
					type="button"
					data-testid="privacy-sync-btn"
					onclick={handleSyncNow}
					disabled={syncing}
					class="rounded-lg border border-border px-3 py-1.5 text-xs font-medium text-ink-primary hover:bg-surface-hover disabled:opacity-60"
				>
					{syncing ? 'Syncing...' : 'Sync Now'}
				</button>
			{/if}
			{#if isOwner}
				<button
					type="button"
					data-testid="privacy-new-card-btn"
					onclick={() => (drawerOpen = true)}
					class="rounded-lg bg-accent-primary px-3 py-1.5 text-xs font-semibold text-accent-primary-text hover:opacity-90"
				>
					+ New Card
				</button>
			{/if}
		</div>
	</div>

	{#if errorMsg}
		<div
			data-testid="privacy-error"
			class="mt-3 rounded-lg border border-status-danger/30 bg-status-danger-bg px-3 py-2 text-xs text-status-danger"
		>
			{errorMsg}
		</div>
	{/if}
	{#if bannerFeedback}
		<div
			data-testid="privacy-feedback"
			class="mt-3 rounded-lg border border-status-good/30 bg-status-good-bg px-3 py-2 text-xs text-status-good"
		>
			{bannerFeedback}
		</div>
	{/if}

	{#if loading}
		<p class="mt-4 text-xs text-ink-muted">Loading Privacy.com cards...</p>
	{:else}
		<div class="mt-4 space-y-4">
			<div class="grid gap-3 rounded-lg border border-border bg-subtle p-3 text-xs sm:grid-cols-2">
				<div class="space-y-1">
					<span class="text-ink-muted">Webhook URL</span>
					<div class="flex items-center gap-2">
						<code class="truncate rounded bg-surface px-2 py-1 text-[11px] text-ink-primary">
							{status.webhook_url}
						</code>
						<button
							type="button"
							data-testid="privacy-copy-webhook-btn"
							onclick={handleCopyWebhook}
							class="shrink-0 rounded border border-border px-2 py-1 text-[11px] font-medium text-ink-secondary hover:bg-surface-hover"
						>
							{copiedWebhook ? 'Copied' : 'Copy'}
						</button>
					</div>
				</div>
				<div class="flex flex-wrap items-center justify-between gap-2">
					<div>
						<span class="block text-ink-muted">Last Sync</span>
						<span class="text-ink-primary">
							{status.last_synced_at
								? new Date(status.last_synced_at).toLocaleString()
								: 'Pending'}
						</span>
						{#if status.last_sync_error}
							<span class="block text-[11px] text-status-danger">{status.last_sync_error}</span>
						{/if}
					</div>
					{#if isOwner}
						<label class="flex items-center gap-2 text-xs text-ink-primary">
							<input
								type="checkbox"
								data-testid="privacy-show-declined-checkbox"
								checked={status.show_declined_in_catchup}
								onchange={(e) => handleToggleShowDeclined((e.currentTarget as HTMLInputElement).checked)}
								class="rounded border-border"
							/>
							Show declined in Catch Up
						</label>
					{/if}
				</div>
			</div>

			<div class="flex items-center justify-between">
				<h3 class="text-sm font-medium text-ink-primary">Virtual Cards ({cards.length})</h3>
				<label class="flex items-center gap-2 text-xs text-ink-muted">
					<input
						type="checkbox"
						data-testid="privacy-show-closed-checkbox"
						checked={showClosed}
						onchange={(e) => void handleToggleShowClosed((e.currentTarget as HTMLInputElement).checked)}
						class="rounded border-border"
					/>
					Show closed / single-use
				</label>
			</div>

			{#if cards.length === 0}
				<p class="rounded-lg border border-dashed border-border p-4 text-center text-xs text-ink-muted">
					No active virtual cards yet. Sync or create a new card to get started.
				</p>
			{:else}
				<div class="overflow-x-auto rounded-lg border border-border">
					<table class="w-full text-left text-xs">
						<thead class="border-b border-border bg-subtle text-ink-muted">
							<tr>
								<th class="px-3 py-2 font-medium">Card</th>
								<th class="px-3 py-2 font-medium">Type</th>
								<th class="px-3 py-2 font-medium">State</th>
								<th class="px-3 py-2 font-medium">Limit</th>
								<th class="px-3 py-2 font-medium">Category</th>
								<th class="px-3 py-2 font-medium">Sync Limit</th>
								<th class="px-3 py-2 font-medium">Auto-Pause</th>
							</tr>
						</thead>
						<tbody class="divide-y divide-border">
							{#each cards as card, idx (card.card_token)}
								{@const disabled = !canEdit || updatingCardToken === card.card_token || card.state === 'CLOSED'}
								<tr class="hover:bg-surface-hover/40">
									<td class="px-3 py-2.5">
										<div class="font-medium text-ink-primary">{card.memo || 'Unnamed card'}</div>
										<div class="text-[11px] text-ink-muted">•••• {card.last_four || '----'}</div>
									</td>
									<td class="px-3 py-2.5">
										<span class="rounded bg-subtle px-1.5 py-0.5 text-[10px] font-medium text-ink-secondary">
											{card.card_type}
										</span>
									</td>
									<td class="px-3 py-2.5">
										<span
											class="rounded px-1.5 py-0.5 text-[10px] font-semibold {card.state === 'OPEN'
												? 'bg-status-good-bg text-status-good'
												: card.state === 'PAUSED'
													? 'bg-status-warn-bg text-status-warn'
													: 'bg-subtle text-ink-muted'}"
										>
											{card.state}
										</span>
										{#if card.paused_by_app}
											<span class="ml-1 text-[10px] text-ink-muted">(auto)</span>
										{/if}
									</td>
									<td class="px-3 py-2.5 text-ink-primary">
										{formatDollars(card.spend_limit_cents)}
										<span class="text-[10px] text-ink-muted">/{card.spend_limit_duration.toLowerCase()}</span>
									</td>
									<td class="px-3 py-2.5 align-top">
										<div class="w-44">
											<CategorySearchPicker
												categories={categories}
												value={card.category_id ?? ''}
												ariaLabel={`Category for ${card.memo || `card ${card.last_four ?? ''}`.trim()}`}
												emptyOptionLabel="Unassigned"
												placeholder="Search categories..."
												collapsible={true}
												disabled={!canEdit || updatingCardToken === card.card_token}
												testIdPrefix={`privacy-card-${idx}-cat`}
												onchange={(next) => void handleCardCategoryChange(card, next)}
											/>
										</div>
									</td>
									<td class="px-3 py-2.5">
										<input
											type="checkbox"
											data-testid={`privacy-card-${idx}-sync-limit`}
											checked={card.sync_envelope_limit}
											disabled={disabled || card.card_type === 'SINGLE_USE' || !card.category_id}
											onchange={(e) =>
												void handleCardPatch(card.card_token, {
													sync_envelope_limit: (e.currentTarget as HTMLInputElement).checked
												})}
											class="rounded border-border"
										/>
									</td>
									<td class="px-3 py-2.5">
										<input
											type="checkbox"
											data-testid={`privacy-card-${idx}-auto-pause`}
											checked={card.auto_pause_when_depleted}
											disabled={disabled || card.card_type === 'SINGLE_USE' || !card.category_id}
											onchange={(e) =>
												void handleCardPatch(card.card_token, {
													auto_pause_when_depleted: (e.currentTarget as HTMLInputElement).checked
												})}
											class="rounded border-border"
										/>
									</td>
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
			{/if}

			{#if isOwner}
				<div class="flex justify-end border-t border-border pt-3">
					{#if confirmDisconnect}
						<div class="flex items-center gap-2 text-xs">
							<span class="text-ink-muted">Remove API credentials?</span>
							<button
								type="button"
								data-testid="privacy-disconnect-cancel-btn"
								onclick={() => (confirmDisconnect = false)}
								class="rounded border border-border px-2.5 py-1 text-ink-secondary"
							>
								Cancel
							</button>
							<button
								type="button"
								data-testid="privacy-disconnect-confirm-btn"
								disabled={disconnecting}
								onclick={handleDisconnect}
								class="rounded bg-status-danger px-2.5 py-1 font-medium text-white hover:opacity-90 disabled:opacity-60"
							>
								{disconnecting ? 'Disconnecting...' : 'Confirm Disconnect'}
							</button>
						</div>
					{:else}
						<button
							type="button"
							data-testid="privacy-disconnect-btn"
							onclick={() => (confirmDisconnect = true)}
							class="text-xs text-status-danger hover:underline"
						>
							Disconnect Privacy.com
						</button>
					{/if}
				</div>
			{/if}
		</div>
	{/if}
</section>

<PrivacyCardDrawer
	isOpen={drawerOpen}
	{categories}
	onClose={() => (drawerOpen = false)}
	onCreated={async () => {
		feedback = 'Privacy.com virtual card created.';
		await loadCards();
	}}
/>
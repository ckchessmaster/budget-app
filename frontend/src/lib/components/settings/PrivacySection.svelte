<script lang="ts">
	import { onMount } from 'svelte';
	import { fetchMonthBudget } from '$lib/api/budget';
	import {
		connectPrivacy,
		disconnectPrivacy,
		fetchPrivacyCards,
		fetchPrivacyStatus,
		triggerPrivacySync,
		updatePrivacyCard,
		updatePrivacySettings
	} from '$lib/api/privacy';
	import { fetchWorkflowStatus } from '$lib/api/simplefin';
	import CategorySearchPicker from '$lib/components/budget/CategorySearchPicker.svelte';
	import PrivacyCardDrawer from '$lib/components/settings/PrivacyCardDrawer.svelte';
	import type { CategoryBudget } from '$lib/types/budget';
	import type { PrivacyCard, PrivacyStatusResponse } from '$lib/types/privacy';
	import { workspace } from '$lib/stores/workspace.svelte';

	let status = $state<PrivacyStatusResponse | null>(null);
	let cards = $state<PrivacyCard[]>([]);
	let categories = $state<CategoryBudget[]>([]);
	let loading = $state(true);
	let errorMsg = $state<string | null>(null);
	let feedback = $state<string | null>(null);

	let apiKeyInput = $state('');
	let webhookSecretInput = $state('');
	let connecting = $state(false);
	let syncing = $state(false);
	let showClosed = $state(false);
	let copiedWebhook = $state(false);
	let confirmDisconnect = $state(false);
	let drawerOpen = $state(false);
	let updatingCardToken = $state<string | null>(null);

	let isOwner = $derived(workspace.isOwner);
	let canEdit = $derived(
		workspace.activeWorkspace?.role === 'owner' || workspace.activeWorkspace?.role === 'member'
	);

	async function pollPrivacyWorkflow(workflowId: string): Promise<void> {
		for (let i = 0; i < 20; i++) {
			const res = await fetchWorkflowStatus(workflowId);
			if (res.status === 'COMPLETED') return;
			if (res.status === 'FAILED') {
				throw new Error(res.last_error || 'Privacy.com sync workflow failed');
			}
			await new Promise((r) => setTimeout(r, 1000));
		}
	}

	function currentMonthKey(): string {
		const now = new Date();
		return `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}`;
	}

	async function loadAll() {
		loading = true;
		errorMsg = null;
		try {
			const [st, budgetData] = await Promise.all([
				fetchPrivacyStatus(),
				fetchMonthBudget(currentMonthKey()).catch(() => null)
			]);
			status = st;
			categories = budgetData?.categories ?? [];
			if (st.connected) {
				cards = await fetchPrivacyCards(showClosed);
			} else {
				cards = [];
			}
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to load Privacy.com integration';
		} finally {
			loading = false;
		}
	}

	onMount(() => {
		void loadAll();
	});

	async function handleConnect(e: SubmitEvent) {
		e.preventDefault();
		errorMsg = null;
		feedback = null;
		const key = apiKeyInput.trim();
		if (!key) {
			errorMsg = 'Privacy.com API key is required.';
			return;
		}
		connecting = true;
		try {
			const res = await connectPrivacy({
				api_key: key,
				webhook_secret: webhookSecretInput.trim() || undefined,
				show_declined_in_catchup: true
			});
			apiKeyInput = '';
			webhookSecretInput = '';
			status = res;
			feedback = 'Connected to Privacy.com. Initial sync started.';
			if (res.workflow_id) {
				await pollPrivacyWorkflow(res.workflow_id).catch(() => null);
			}
			await loadAll();
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to connect Privacy.com';
		} finally {
			connecting = false;
		}
	}

	async function handleSyncNow() {
		syncing = true;
		errorMsg = null;
		feedback = null;
		try {
			const { workflow_id } = await triggerPrivacySync();
			await pollPrivacyWorkflow(workflow_id);
			feedback = 'Privacy.com sync completed.';
			await loadAll();
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Privacy.com sync failed';
		} finally {
			syncing = false;
		}
	}

	async function handleToggleShowDeclined(next: boolean) {
		if (!status || !isOwner) return;
		errorMsg = null;
		try {
			status = await updatePrivacySettings({ show_declined_in_catchup: next });
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to update setting';
		}
	}

	async function handleCopyWebhook() {
		if (!status?.webhook_url) return;
		try {
			await navigator.clipboard.writeText(status.webhook_url);
			copiedWebhook = true;
			setTimeout(() => (copiedWebhook = false), 2000);
		} catch {
			errorMsg = 'Could not copy webhook URL';
		}
	}

	async function handleDisconnect() {
		errorMsg = null;
		try {
			await disconnectPrivacy();
			confirmDisconnect = false;
			feedback = 'Privacy.com disconnected. Historical clearing transactions were preserved.';
			await loadAll();
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to disconnect Privacy.com';
		}
	}

	async function handleToggleShowClosed(next: boolean) {
		showClosed = next;
		if (!status?.connected) return;
		try {
			cards = await fetchPrivacyCards(showClosed);
		} catch (err) {
			errorMsg = err instanceof Error ? err.message : 'Failed to load cards';
		}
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

<section class="rounded-xl border border-border bg-surface p-5 shadow-xs">
	<div class="flex flex-wrap items-start justify-between gap-3">
		<div>
			<h2 class="text-base font-semibold text-text-primary">Privacy.com Virtual Cards</h2>
			<p class="mt-0.5 text-xs text-text-muted">
				Ingest virtual card charges in real time, route spend to envelopes, and auto-match
				Privacy Clearing transfers.
			</p>
		</div>
		{#if status?.connected}
			<div class="flex items-center gap-2">
				{#if canEdit}
					<button
						type="button"
						onclick={handleSyncNow}
						disabled={syncing}
						class="rounded-lg border border-border px-3 py-1.5 text-xs font-medium text-text-primary hover:bg-surface-hover disabled:opacity-60"
					>
						{syncing ? 'Syncing...' : 'Sync Now'}
					</button>
				{/if}
				{#if isOwner}
					<button
						type="button"
						onclick={() => (drawerOpen = true)}
						class="rounded-lg bg-accent px-3 py-1.5 text-xs font-semibold text-white hover:opacity-90"
					>
						+ New Card
					</button>
				{/if}
			</div>
		{/if}
	</div>

	{#if errorMsg}
		<div class="mt-3 rounded-lg border border-red-500/30 bg-red-500/10 px-3 py-2 text-xs text-red-400">
			{errorMsg}
		</div>
	{/if}
	{#if feedback}
		<div class="mt-3 rounded-lg border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-400">
			{feedback}
		</div>
	{/if}

	{#if loading}
		<p class="mt-4 text-xs text-text-muted">Loading Privacy.com status...</p>
	{:else if !status?.connected}
		{#if isOwner}
			<form onsubmit={handleConnect} class="mt-4 space-y-3 rounded-lg border border-border bg-surface-subtle/40 p-4">
				<div class="grid gap-3 sm:grid-cols-2">
					<label class="flex flex-col gap-1 text-xs font-medium text-text-secondary">
						API Key
						<input
							type="password"
							bind:value={apiKeyInput}
							placeholder="Privacy.com API key"
							autocomplete="off"
							class="rounded-lg border border-border bg-surface px-3 py-2 text-sm text-text-primary"
						/>
					</label>
					<label class="flex flex-col gap-1 text-xs font-medium text-text-secondary">
						Webhook Secret (optional)
						<input
							type="password"
							bind:value={webhookSecretInput}
							placeholder="Used to verify X-Privacy-HMAC"
							autocomplete="off"
							class="rounded-lg border border-border bg-surface px-3 py-2 text-sm text-text-primary"
						/>
					</label>
				</div>
				<div class="flex items-center justify-between gap-2">
					<p class="text-[11px] text-text-muted">
						API keys are encrypted at rest with the workspace Vault key.
					</p>
					<button
						type="submit"
						disabled={connecting}
						class="rounded-lg bg-accent px-4 py-2 text-xs font-semibold text-white hover:opacity-90 disabled:opacity-60"
					>
						{connecting ? 'Connecting...' : 'Connect Privacy.com'}
					</button>
				</div>
			</form>
		{:else}
			<p class="mt-4 text-xs text-text-muted">
				Privacy.com is not connected. Ask a workspace Owner to connect an API key.
			</p>
		{/if}
	{:else}
		<div class="mt-4 space-y-4">
			<div class="grid gap-3 rounded-lg border border-border bg-surface-subtle/40 p-3 text-xs sm:grid-cols-2">
				<div class="space-y-1">
					<span class="text-text-muted">Webhook URL</span>
					<div class="flex items-center gap-2">
						<code class="truncate rounded bg-surface px-2 py-1 text-[11px] text-text-primary">
							{status.webhook_url}
						</code>
						<button
							type="button"
							onclick={handleCopyWebhook}
							class="shrink-0 rounded border border-border px-2 py-1 text-[11px] font-medium text-text-secondary hover:bg-surface-hover"
						>
							{copiedWebhook ? 'Copied' : 'Copy'}
						</button>
					</div>
				</div>
				<div class="flex flex-wrap items-center justify-between gap-2">
					<div>
						<span class="block text-text-muted">Last Sync</span>
						<span class="text-text-primary">
							{status.last_synced_at
								? new Date(status.last_synced_at).toLocaleString()
								: 'Pending'}
						</span>
						{#if status.last_sync_error}
							<span class="block text-[11px] text-red-400">{status.last_sync_error}</span>
						{/if}
					</div>
					{#if isOwner}
						<label class="flex items-center gap-2 text-xs text-text-primary">
							<input
								type="checkbox"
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
				<h3 class="text-sm font-medium text-text-primary">Virtual Cards ({cards.length})</h3>
				<label class="flex items-center gap-2 text-xs text-text-muted">
					<input
						type="checkbox"
						checked={showClosed}
						onchange={(e) => handleToggleShowClosed((e.currentTarget as HTMLInputElement).checked)}
						class="rounded border-border"
					/>
					Show closed / single-use
				</label>
			</div>

			{#if cards.length === 0}
				<p class="rounded-lg border border-dashed border-border p-4 text-center text-xs text-text-muted">
					No active virtual cards yet. Sync or create a new card to get started.
				</p>
			{:else}
				<div class="overflow-x-auto rounded-lg border border-border">
					<table class="w-full text-left text-xs">
						<thead class="border-b border-border bg-surface-subtle/60 text-text-muted">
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
										<div class="font-medium text-text-primary">{card.memo || 'Unnamed card'}</div>
										<div class="text-[11px] text-text-muted">•••• {card.last_four || '----'}</div>
									</td>
									<td class="px-3 py-2.5">
										<span class="rounded bg-surface-subtle px-1.5 py-0.5 text-[10px] font-medium text-text-secondary">
											{card.card_type}
										</span>
									</td>
									<td class="px-3 py-2.5">
										<span
											class="rounded px-1.5 py-0.5 text-[10px] font-semibold {card.state === 'OPEN'
												? 'bg-emerald-500/15 text-emerald-400'
												: card.state === 'PAUSED'
													? 'bg-amber-500/15 text-amber-400'
													: 'bg-zinc-500/20 text-text-muted'}"
										>
											{card.state}
										</span>
										{#if card.paused_by_app}
											<span class="ml-1 text-[10px] text-text-muted">(auto)</span>
										{/if}
									</td>
									<td class="px-3 py-2.5 text-text-primary">
										{formatDollars(card.spend_limit_cents)}
										<span class="text-[10px] text-text-muted">/{card.spend_limit_duration.toLowerCase()}</span>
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
							<span class="text-text-muted">Remove API credentials?</span>
							<button
								type="button"
								onclick={() => (confirmDisconnect = false)}
								class="rounded border border-border px-2.5 py-1 text-text-secondary"
							>
								Cancel
							</button>
							<button
								type="button"
								onclick={handleDisconnect}
								class="rounded bg-red-600 px-2.5 py-1 font-medium text-white hover:bg-red-700"
							>
								Confirm Disconnect
							</button>
						</div>
					{:else}
						<button
							type="button"
							onclick={() => (confirmDisconnect = true)}
							class="text-xs text-red-400 hover:underline"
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
		await loadAll();
	}}
/>

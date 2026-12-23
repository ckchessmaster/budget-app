<script lang="ts">
	import { onMount } from 'svelte';
	import {
		createPlatformInvitation,
		deleteAdminTemporalSchedule,
		deleteAdminWorkspace,
		deletePlatformUser,
		disconnectAdminStripeAccount,
		fetchAdminHealth,
		fetchAdminPlaidOverview,
		fetchAdminStripeOverview,
		fetchAdminWorkspaces,
		fetchPlatformInvitations,
		fetchPlatformUsers,
		refreshAdminStripeAccountBalance,
		revokeAdminPlaidItem,
		revokePlatformInvitation,
		fetchAdminReceiptVisionSettings,
		testAdminReceiptVision,
		updateAdminReceiptVisionSettings,
		type ReceiptVisionSettings,
		type ReceiptVisionTestResult,
		updateAdminPlaidSettings,
		updateAdminWorkspacePlaidQuota,
		updateAdminWorkspaceStripeQuota,
		updatePlatformUserStatus,
		type AdminHealthResponse,
		type AdminPlaidItem,
		type AdminPlaidOverview,
		type AdminPlaidWorkspaceRow,
		type AdminStripeAccountRow,
		type AdminStripeOverview,
		type AdminStripeWorkspaceRow,
		type AdminWorkspaceOverview,
		type PlatformInvitation,
		type PlatformInviteStatus,
		type PlatformUser
	} from '$lib/api/admin';
	import { ApiError } from '$lib/api/workspaces';
	import { getAppVersion } from '$lib/config';
	import { auth } from '$lib/stores/auth.svelte';

	const appVersion = getAppVersion();

	type AdminTab = 'invites' | 'users' | 'plaid' | 'stripe' | 'vision' | 'health';
	const TABS: Array<{ id: AdminTab; label: string }> = [
		{ id: 'invites', label: 'Invites' },
		{ id: 'users', label: 'Users & Workspaces' },
		{ id: 'plaid', label: 'Plaid' },
		{ id: 'stripe', label: 'Stripe' },
		{ id: 'vision', label: 'Receipt Vision' },
		{ id: 'health', label: 'System Health' }
	];

	let activeTab = $state<AdminTab>('invites');
	let loading = $state(true);
	let errorBanner = $state<string | null>(null);

	let invitations = $state<PlatformInvitation[]>([]);
	let users = $state<PlatformUser[]>([]);
	let workspaces = $state<AdminWorkspaceOverview[]>([]);
	let health = $state<AdminHealthResponse | null>(null);
	let plaidOverview = $state<AdminPlaidOverview | null>(null);
	let plaidTrialModeInput = $state(true);
	let plaidGlobalLimitInput = $state(10);
	let savingPlaidSettings = $state(false);
	let busyPlaidWorkspaceId = $state<string | null>(null);
	let plaidItemToRevoke = $state<AdminPlaidItem | null>(null);
	let revokePlaidDialogEl = $state<HTMLDialogElement | null>(null);
	let revokingPlaidItem = $state(false);
	let stripeOverview = $state<AdminStripeOverview | null>(null);
	let busyStripeWorkspaceId = $state<string | null>(null);
	let stripeAccountToDisconnect = $state<AdminStripeAccountRow | null>(null);
	let disconnectStripeDialogEl = $state<HTMLDialogElement | null>(null);
	let disconnectingStripeAccount = $state(false);
	let refreshingStripeAccountId = $state<string | null>(null);
	let stripeActionBanner = $state<string | null>(null);

	// Receipt Vision (global OpenAI-compatible extractor) form state
	let visionSettings = $state<ReceiptVisionSettings | null>(null);
	let visionEnabledInput = $state(false);
	let visionBaseUrlInput = $state('');
	let visionModelInput = $state('');
	let visionApiKeyInput = $state('');
	let visionClearKey = $state(false);
	let visionTimeoutInput = $state(60);
	let savingVision = $state(false);
	let testingVision = $state(false);
	let visionTestResult = $state<ReceiptVisionTestResult | null>(null);
	let visionAvailableModels = $state<string[]>([]);
	let visionCustomModelMode = $state(false);
	let visionBanner = $state<string | null>(null);
	let visionError = $state<string | null>(null);

	const visionModelOptions = $derived.by(() => {
		const current = visionModelInput.trim();
		if (current && !visionAvailableModels.includes(current)) {
			return [current, ...visionAvailableModels];
		}
		return visionAvailableModels;
	});

	// Generate invite form state
	let inviteLabel = $state('');
	let inviteExpiresHours = $state(168);
	let inviteEmail = $state('');
	let creatingInvite = $state(false);
	let revokingInviteId = $state<string | null>(null);

	// Invitations table status filter
	type InviteStatusFilter = PlatformInviteStatus | 'ALL';
	const INVITE_FILTERS: Array<{ id: InviteStatusFilter; label: string }> = [
		{ id: 'ACTIVE', label: 'Active' },
		{ id: 'REDEEMED', label: 'Redeemed' },
		{ id: 'REVOKED', label: 'Revoked' },
		{ id: 'EXPIRED', label: 'Expired' },
		{ id: 'ALL', label: 'All' }
	];
	let inviteStatusFilter = $state<InviteStatusFilter>('ACTIVE');

	const inviteCounts = $derived.by(() => {
		const counts: Record<InviteStatusFilter, number> = {
			ALL: invitations.length,
			ACTIVE: 0,
			REDEEMED: 0,
			REVOKED: 0,
			EXPIRED: 0
		};
		for (const inv of invitations) {
			counts[inv.status as InviteStatusFilter] = (counts[inv.status as InviteStatusFilter] ?? 0) + 1;
		}
		return counts;
	});

	const visibleInvitations = $derived(
		inviteStatusFilter === 'ALL' ? invitations : invitations.filter((inv) => inv.status === inviteStatusFilter)
	);

	// Copy Link modal state
	let copyDialogEl: HTMLDialogElement | null = $state(null);
	let createdInvite = $state<PlatformInvitation | null>(null);
	let copied = $state(false);

	// User lifecycle state
	let busyUserId = $state<string | null>(null);
	let deleteDialogEl: HTMLDialogElement | null = $state(null);
	let userToDelete = $state<PlatformUser | null>(null);
	let confirmEmailInput = $state('');
	let deletingUser = $state(false);

	let healthLoading = $state(false);
	let deletingScheduleId = $state<string | null>(null);

	function errText(err: unknown): string {
		if (err instanceof ApiError) return err.message;
		return err instanceof Error ? err.message : 'Request failed';
	}

	async function loadAll() {
		loading = true;
		errorBanner = null;
		try {
			const [invList, userList, wsList, healthRes, plaidRes, stripeRes, visionRes] = await Promise.all([
				fetchPlatformInvitations(),
				fetchPlatformUsers(),
				fetchAdminWorkspaces(),
				fetchAdminHealth(),
				fetchAdminPlaidOverview().catch(() => null),
				fetchAdminStripeOverview().catch(() => null),
				fetchAdminReceiptVisionSettings().catch(() => null)
			]);
			invitations = invList;
			users = userList;
			workspaces = wsList;
			health = healthRes;
			plaidOverview =
				plaidRes && Array.isArray(plaidRes.workspaces)
					? plaidRes
					: null;
			stripeOverview =
				stripeRes && Array.isArray(stripeRes.workspaces)
					? stripeRes
					: null;
			if (plaidOverview) {
				plaidTrialModeInput = plaidOverview.is_trial_mode;
				plaidGlobalLimitInput = plaidOverview.global_item_limit;
			}
			if (visionRes) {
				applyVisionSettings(visionRes);
			}
		} catch (err) {
			errorBanner = errText(err);
		} finally {
			loading = false;
		}
	}

	onMount(() => {
		void loadAll();
	});

	async function refreshHealth() {
		healthLoading = true;
		errorBanner = null;
		try {
			health = await fetchAdminHealth();
		} catch (err) {
			errorBanner = errText(err);
		} finally {
			healthLoading = false;
		}
	}

	function handleTabKeydown(e: KeyboardEvent, idx: number) {
		let nextIdx = idx;
		if (e.key === 'ArrowRight') nextIdx = (idx + 1) % TABS.length;
		else if (e.key === 'ArrowLeft') nextIdx = (idx - 1 + TABS.length) % TABS.length;
		else if (e.key === 'Home') nextIdx = 0;
		else if (e.key === 'End') nextIdx = TABS.length - 1;
		else return;

		e.preventDefault();
		const target = TABS[nextIdx];
		activeTab = target.id;
		const btn = document.getElementById(`admin-tab-${target.id}`);
		btn?.focus();
	}

	async function handleCreateInvite(e: SubmitEvent) {
		e.preventDefault();
		creatingInvite = true;
		errorBanner = null;
		try {
			const created = await createPlatformInvitation({
				label: inviteLabel.trim(),
				expires_in_hours: Number(inviteExpiresHours) || 168,
				email: inviteEmail.trim() || undefined
			});
			invitations = [created, ...invitations];
			inviteLabel = '';
			inviteEmail = '';
			createdInvite = created;
			copied = false;
			copyDialogEl?.showModal();
		} catch (err) {
			errorBanner = errText(err);
		} finally {
			creatingInvite = false;
		}
	}

	function closeCopyDialog() {
		copyDialogEl?.close();
		createdInvite = null;
		copied = false;
	}

	async function copyInviteURL() {
		if (!createdInvite?.invite_url) return;
		try {
			await navigator.clipboard?.writeText(createdInvite.invite_url);
			copied = true;
		} catch {
			copied = false;
		}
	}

	async function handleRevokeInvite(id: string) {
		revokingInviteId = id;
		errorBanner = null;
		try {
			await revokePlatformInvitation(id);
			invitations = invitations.map((inv) =>
				inv.id === id ? { ...inv, status: 'REVOKED' } : inv
			);
		} catch (err) {
			errorBanner = errText(err);
		} finally {
			revokingInviteId = null;
		}
	}

	async function handleToggleUserStatus(user: PlatformUser) {
		busyUserId = user.user_id;
		errorBanner = null;
		try {
			const updated = await updatePlatformUserStatus(user.user_id, !user.is_active);
			users = users.map((u) =>
				u.user_id === user.user_id ? { ...u, is_active: updated.is_active } : u
			);
		} catch (err) {
			errorBanner = errText(err);
		} finally {
			busyUserId = null;
		}
	}

	function openDeleteModal(user: PlatformUser) {
		userToDelete = user;
		confirmEmailInput = '';
		deleteDialogEl?.showModal();
	}

	function closeDeleteModal() {
		deleteDialogEl?.close();
		userToDelete = null;
		confirmEmailInput = '';
	}

	async function confirmDeleteUser(e: SubmitEvent) {
		e.preventDefault();
		if (!userToDelete) return;
		if (confirmEmailInput.trim().toLowerCase() !== userToDelete.email.toLowerCase()) return;

		deletingUser = true;
		errorBanner = null;
		try {
			await deletePlatformUser(userToDelete.user_id);
			const deletedId = userToDelete.user_id;
			const deletedEmail = userToDelete.email.toLowerCase();
			users = users.filter((u) => u.user_id !== deletedId);
			workspaces = workspaces.filter((w) => w.owner_email.toLowerCase() !== deletedEmail);
			closeDeleteModal();
		} catch (err) {
			errorBanner = errText(err);
		} finally {
			deletingUser = false;
		}
	}

	let workspaceToDelete = $state<AdminWorkspaceOverview | null>(null);
	let confirmWorkspaceNameInput = $state('');
	let deletingWorkspace = $state(false);
	let deleteWorkspaceDialogEl: HTMLDialogElement | undefined = $state();

	function openDeleteWorkspaceModal(ws: AdminWorkspaceOverview) {
		workspaceToDelete = ws;
		confirmWorkspaceNameInput = '';
		deleteWorkspaceDialogEl?.showModal();
	}

	function closeDeleteWorkspaceModal() {
		deleteWorkspaceDialogEl?.close();
		workspaceToDelete = null;
		confirmWorkspaceNameInput = '';
	}

	async function confirmDeleteWorkspace(e: SubmitEvent) {
		e.preventDefault();
		if (!workspaceToDelete) return;
		if (confirmWorkspaceNameInput.trim() !== workspaceToDelete.workspace_name) return;

		deletingWorkspace = true;
		errorBanner = null;
		try {
			await deleteAdminWorkspace(workspaceToDelete.workspace_id);
			const deletedId = workspaceToDelete.workspace_id;
			workspaces = workspaces.filter((w) => w.workspace_id !== deletedId);
			closeDeleteWorkspaceModal();
		} catch (err) {
			errorBanner = errText(err);
		} finally {
			deletingWorkspace = false;
		}
	}

	function applyVisionSettings(settings: ReceiptVisionSettings) {
		visionSettings = settings;
		visionEnabledInput = settings.enabled;
		visionBaseUrlInput = settings.base_url ?? '';
		visionModelInput = settings.model ?? '';
		visionTimeoutInput = settings.timeout_seconds ?? 60;
		visionApiKeyInput = '';
		visionClearKey = false;
	}

	async function handleSaveVisionSettings(e: SubmitEvent) {
		e.preventDefault();
		savingVision = true;
		visionBanner = null;
		visionError = null;
		try {
			const payload: {
				enabled: boolean;
				base_url: string;
				model: string;
				timeout_seconds: number;
				api_key?: string;
				clear_api_key?: boolean;
			} = {
				enabled: visionEnabledInput,
				base_url: visionBaseUrlInput.trim(),
				model: visionModelInput.trim(),
				timeout_seconds: Number(visionTimeoutInput) || 60
			};
			if (visionClearKey) {
				payload.clear_api_key = true;
			} else if (visionApiKeyInput.trim()) {
				payload.api_key = visionApiKeyInput.trim();
			}
			const updated = await updateAdminReceiptVisionSettings(payload);
			applyVisionSettings(updated);
			visionBanner = 'Receipt vision settings saved.';
		} catch (err) {
			visionError = errText(err);
		} finally {
			savingVision = false;
		}
	}

	async function handleTestVision() {
		testingVision = true;
		visionBanner = null;
		visionError = null;
		visionTestResult = null;
		try {
			const payload: { base_url?: string; model?: string; api_key?: string } = {
				base_url: visionBaseUrlInput.trim(),
				model: visionModelInput.trim()
			};
			if (visionApiKeyInput.trim()) {
				payload.api_key = visionApiKeyInput.trim();
			}
			const res = await testAdminReceiptVision(payload);
			visionTestResult = res;
			if (res.ok) {
				const loaded = res.models ?? [];
				visionAvailableModels = loaded;
				if (loaded.length > 0) {
					if (!visionModelInput.trim()) {
						visionModelInput = loaded[0];
					}
					visionCustomModelMode = false;
				}
			}
		} catch (err) {
			visionError = errText(err);
		} finally {
			testingVision = false;
		}
	}

	function handleVisionModelSelectChange(e: Event) {
		const val = (e.currentTarget as HTMLSelectElement).value;
		if (val === '__custom__') {
			visionCustomModelMode = true;
			return;
		}
		visionModelInput = val;
	}

	async function handleSavePlaidSettings(e: SubmitEvent) {
		e.preventDefault();
		savingPlaidSettings = true;
		errorBanner = null;
		try {
			const updated = await updateAdminPlaidSettings({
				is_trial_mode: plaidTrialModeInput,
				global_item_limit: Math.max(0, Number(plaidGlobalLimitInput) || 0)
			});
			if (plaidOverview) {
				plaidOverview = {
					...plaidOverview,
					is_trial_mode: updated.is_trial_mode,
					global_item_limit: updated.global_item_limit
				};
			}
		} catch (err) {
			errorBanner = errText(err);
		} finally {
			savingPlaidSettings = false;
		}
	}

	async function handleUpdatePlaidQuota(
		row: AdminPlaidWorkspaceRow,
		nextEnabled: boolean,
		nextMaxItems: number
	) {
		busyPlaidWorkspaceId = row.workspace_id;
		errorBanner = null;
		try {
			const clamped = Math.max(0, Math.floor(Number(nextMaxItems) || 0));
			await updateAdminWorkspacePlaidQuota(row.workspace_id, {
				plaid_enabled: nextEnabled,
				max_allowed_items: clamped
			});
			if (plaidOverview) {
				plaidOverview = {
					...plaidOverview,
					workspaces: plaidOverview.workspaces.map((ws) =>
						ws.workspace_id === row.workspace_id
							? { ...ws, plaid_enabled: nextEnabled, max_allowed_items: clamped }
							: ws
					)
				};
			}
		} catch (err) {
			errorBanner = errText(err);
		} finally {
			busyPlaidWorkspaceId = null;
		}
	}

	function openRevokePlaidModal(item: AdminPlaidItem) {
		plaidItemToRevoke = item;
		revokePlaidDialogEl?.showModal();
	}

	function closeRevokePlaidModal() {
		revokePlaidDialogEl?.close();
		plaidItemToRevoke = null;
	}

	async function confirmRevokePlaidItem() {
		if (!plaidItemToRevoke) return;
		revokingPlaidItem = true;
		errorBanner = null;
		try {
			await revokeAdminPlaidItem(plaidItemToRevoke.id);
			plaidOverview = await fetchAdminPlaidOverview();
			closeRevokePlaidModal();
		} catch (err) {
			errorBanner = errText(err);
		} finally {
			revokingPlaidItem = false;
		}
	}

	async function handleUpdateStripeQuota(
		row: AdminStripeWorkspaceRow,
		nextEnabled: boolean,
		nextMax: number
	) {
		busyStripeWorkspaceId = row.workspace_id;
		errorBanner = null;
		const clamped = Math.max(0, nextMax);
		try {
			await updateAdminWorkspaceStripeQuota(row.workspace_id, {
				stripe_enabled: nextEnabled,
				stripe_max_connections: clamped
			});
			if (stripeOverview) {
				stripeOverview = {
					...stripeOverview,
					workspaces: stripeOverview.workspaces.map((ws) =>
						ws.workspace_id === row.workspace_id
							? { ...ws, stripe_enabled: nextEnabled, stripe_max_connections: clamped }
							: ws
					)
				};
			}
		} catch (err) {
			errorBanner = errText(err);
		} finally {
			busyStripeWorkspaceId = null;
		}
	}

	// Removed (soft-deleted) Stripe rows are kept for 6-month usage history but
	// hidden from the default chip list to avoid clutter; toggled per workspace.
	let showRemovedStripeAccounts = $state<Record<string, boolean>>({});

	function activeStripeAccountsFor(ws: AdminStripeWorkspaceRow): AdminStripeAccountRow[] {
		return ws.accounts.filter((a) => a.status !== 'removed');
	}

	function removedStripeAccountsFor(ws: AdminStripeWorkspaceRow): AdminStripeAccountRow[] {
		return ws.accounts.filter((a) => a.status === 'removed');
	}

	function openDisconnectStripeModal(acct: AdminStripeAccountRow) {
		stripeAccountToDisconnect = acct;
		disconnectStripeDialogEl?.showModal();
	}

	function closeDisconnectStripeModal() {
		disconnectStripeDialogEl?.close();
		stripeAccountToDisconnect = null;
	}

	async function confirmDisconnectStripeAccount() {
		if (!stripeAccountToDisconnect) return;
		disconnectingStripeAccount = true;
		errorBanner = null;
		try {
			await disconnectAdminStripeAccount(stripeAccountToDisconnect.id);
			stripeOverview = await fetchAdminStripeOverview();
			closeDisconnectStripeModal();
		} catch (err) {
			errorBanner = errText(err);
		} finally {
			disconnectingStripeAccount = false;
		}
	}

	async function handleRefreshStripeBalance(acct: AdminStripeAccountRow) {
		refreshingStripeAccountId = acct.id;
		errorBanner = null;
		stripeActionBanner = null;
		try {
			const res = await refreshAdminStripeAccountBalance(acct.id);
			if (res.status === 'refreshed') {
				stripeActionBanner = `Balance refreshed for ${acct.institution_name} · ${acct.display_name}.`;
			} else {
				stripeActionBanner = `Balance refresh queued (webhook pending) for ${acct.institution_name} · ${acct.display_name}.`;
			}
			stripeOverview = await fetchAdminStripeOverview();
		} catch (err) {
			if (err instanceof ApiError) {
				switch (err.code) {
					case 'balances_permission_missing':
						errorBanner = `${acct.institution_name} · ${acct.display_name} was linked without balances permission; owner must re-link to enable balance refreshes.`;
						break;
					case 'stripe_balance_refresh_failed':
						errorBanner = `Stripe could not refresh the balance for ${acct.institution_name} · ${acct.display_name}. Verify the account is still linked in Stripe or check backend logs.`;
						break;
					case 'stripe_account_not_active':
						errorBanner = `${acct.institution_name} · ${acct.display_name} is not active (${acct.status}) and cannot be refreshed.`;
						break;
					case 'stripe_not_configured':
						errorBanner = 'Stripe Financial Connections is not configured on the server.';
						break;
					default:
						errorBanner = errText(err);
				}
			} else {
				errorBanner = errText(err);
			}
		} finally {
			refreshingStripeAccountId = null;
		}
	}

	async function handleDeleteSchedule(scheduleId: string) {
		deletingScheduleId = scheduleId;
		errorBanner = null;
		try {
			await deleteAdminTemporalSchedule(scheduleId);
			health = await fetchAdminHealth();
		} catch (err) {
			errorBanner = errText(err);
		} finally {
			deletingScheduleId = null;
		}
	}

	function formatUptime(seconds: number): string {
		if (seconds < 60) return `${seconds}s`;
		const days = Math.floor(seconds / 86400);
		const hours = Math.floor((seconds % 86400) / 3600);
		const mins = Math.floor((seconds % 3600) / 60);
		if (days > 0) return `${days}d ${hours}h ${mins}m`;
		if (hours > 0) return `${hours}h ${mins}m`;
		return `${mins}m`;
	}

	function statusBadgeClass(status: string): string {
		switch (status) {
			case 'ACTIVE':
			case 'OK':
			case 'ok':
				return 'bg-status-good-bg text-status-good';
			case 'REDEEMED':
				return 'bg-accent-tint text-accent-pop';
			case 'ERROR':
			case 'REVOKED':
			case 'degraded':
			case 'error':
				return 'bg-status-danger-bg text-status-danger';
			default:
				return 'bg-status-warn-bg text-status-warn';
		}
	}
</script>

<div class="max-w-6xl mx-auto px-4 sm:px-6 py-6 space-y-6">
	<div class="flex flex-wrap items-center justify-between gap-3">
		<div>
			<div class="flex flex-wrap items-center gap-2">
				<h2 class="text-xl font-bold text-ink-primary">Platform Administration</h2>
				<span
					data-testid="admin-system-version"
					class="text-[11px] font-mono font-medium px-2 py-0.5 rounded-full bg-subtle border border-border text-ink-secondary"
				>
					{appVersion}
				</span>
			</div>
			<p class="text-xs text-ink-secondary mt-0.5">
				Invite-only friend onboarding, user lifecycle, privacy-safe workspace metadata, and system health.
			</p>
		</div>
	</div>

	{#if errorBanner}
		<div
			data-testid="admin-error-banner"
			role="alert"
			class="rounded-xl border border-status-danger/30 bg-status-danger-bg px-4 py-3 text-xs text-status-danger font-medium"
		>
			Error: {errorBanner}
		</div>
	{/if}

	<div class="border-b border-border overflow-x-auto">
		<div
			role="tablist"
			aria-label="Platform Administration Sections"
			class="flex items-center gap-1 min-w-max"
		>
			{#each TABS as tab, idx}
				<button
					type="button"
					role="tab"
					id="admin-tab-{tab.id}"
					aria-selected={activeTab === tab.id}
					tabindex={activeTab === tab.id ? 0 : -1}
					onclick={() => (activeTab = tab.id)}
					onkeydown={(e) => handleTabKeydown(e, idx)}
					data-testid="admin-tab-{tab.id}"
					class="admin-tab relative px-4 py-2.5 text-xs font-semibold transition-colors whitespace-nowrap {activeTab === tab.id
						? 'text-accent-pop'
						: 'text-ink-secondary hover:text-ink-primary'}"
				>
					{tab.label}
				</button>
			{/each}
		</div>
	</div>

	{#if loading}
		<div class="py-10 text-center text-xs text-ink-secondary">Loading platform admin data...</div>
	{:else}
		<!-- Tab 1: Invites -->
		<div role="tabpanel" aria-labelledby="admin-tab-invites" hidden={activeTab !== 'invites'}>
			<div class="space-y-6">
				<section class="rounded-xl border border-border bg-surface p-5 space-y-4">
					<div>
						<h3 class="text-sm font-semibold text-ink-primary">Generate Single-Use Invite Link</h3>
						<p class="text-xs text-ink-secondary mt-0.5">
							Creates a single-use token for a friend to register their Authentik account. Optionally send it via email.
						</p>
					</div>

					<form onsubmit={handleCreateInvite} class="grid grid-cols-1 sm:grid-cols-4 gap-3 items-end">
						<div>
							<label for="invite-label" class="block text-xs font-medium text-ink-primary mb-1">
								Label (optional)
							</label>
							<input
								id="invite-label"
								type="text"
								maxlength="120"
								placeholder="For Mike"
								bind:value={inviteLabel}
								class="w-full rounded-lg border border-border bg-subtle px-3 py-2 text-xs text-ink-primary"
							/>
						</div>

						<div>
							<label for="invite-expiration" class="block text-xs font-medium text-ink-primary mb-1">
								Expires In
							</label>
							<select
								id="invite-expiration"
								bind:value={inviteExpiresHours}
								class="w-full rounded-lg border border-border bg-subtle px-3 py-2 text-xs text-ink-primary"
							>
								<option value={24}>24 hours</option>
								<option value={168}>7 days</option>
								<option value={720}>30 days</option>
							</select>
						</div>

						<div>
							<label for="invite-email" class="block text-xs font-medium text-ink-primary mb-1">
								Send via Email (optional)
							</label>
							<input
								id="invite-email"
								type="email"
								spellcheck="false"
								placeholder="friend@example.com"
								bind:value={inviteEmail}
								class="w-full rounded-lg border border-border bg-subtle px-3 py-2 text-xs text-ink-primary"
							/>
						</div>

						<button
							type="submit"
							disabled={creatingInvite}
							data-testid="generate-invite-btn"
							class="rounded-lg bg-accent-primary text-accent-primary-text px-4 py-2 text-xs font-semibold hover:opacity-90 disabled:opacity-50"
						>
							{creatingInvite ? 'Generating...' : 'Generate Invite Link'}
						</button>
					</form>
				</section>

				<section class="rounded-xl border border-border bg-surface overflow-hidden">
					<div class="px-5 py-3.5 border-b border-border flex items-center justify-between">
						<h3 class="text-sm font-semibold text-ink-primary">Platform Invitations</h3>
						<span class="text-xs text-ink-secondary" data-testid="invite-count">
							{inviteStatusFilter === 'ALL'
								? `${invitations.length} total`
								: `${visibleInvitations.length} of ${invitations.length} shown`}
						</span>
					</div>

					<div
						class="px-5 py-2.5 border-b border-border flex flex-wrap items-center gap-1.5"
						role="group"
						aria-label="Filter invitations by status"
					>
						{#each INVITE_FILTERS as filter (filter.id)}
							{@const selected = inviteStatusFilter === filter.id}
							<button
								type="button"
								onclick={() => (inviteStatusFilter = filter.id)}
								aria-pressed={selected}
								data-testid={`invite-filter-${filter.id.toLowerCase()}`}
								class="rounded-full border px-2.5 py-0.5 text-[11px] font-semibold transition-colors {selected &&
								filter.id !== 'ALL'
									? `${statusBadgeClass(filter.id)} border-transparent`
									: selected
										? 'bg-accent-tint text-accent-pop border-transparent'
										: 'bg-subtle text-ink-secondary border-border hover:text-ink-primary'}"
							>
								{filter.label} ({inviteCounts[filter.id]})
							</button>
						{/each}
					</div>

					<div class="overflow-x-auto">
						<table class="w-full text-left text-xs">
							<thead class="bg-subtle text-ink-secondary border-b border-border">
								<tr>
									<th class="px-4 py-2.5 font-medium">Label</th>
									<th class="px-4 py-2.5 font-medium">Recipient</th>
									<th class="px-4 py-2.5 font-medium">Status</th>
									<th class="px-4 py-2.5 font-medium">Expires</th>
									<th class="px-4 py-2.5 font-medium">Redeemed</th>
									<th class="px-4 py-2.5 font-medium text-right">Actions</th>
								</tr>
							</thead>
							<tbody class="divide-y divide-border">
								{#if visibleInvitations.length === 0}
									<tr>
										<td colspan="6" class="px-4 py-6 text-center text-ink-secondary">
											{#if invitations.length === 0}
												No platform invitations generated yet.
											{:else}
												No {INVITE_FILTERS.find((f) => f.id === inviteStatusFilter)?.label.toLowerCase()}
												invitations.
											{/if}
										</td>
									</tr>
								{:else}
									{#each visibleInvitations as inv (inv.id)}
										<tr data-testid="invite-row-{inv.id}">
											<td class="px-4 py-3 font-medium text-ink-primary">
												{inv.label || 'Untitled invite'}
											</td>
											<td class="px-4 py-3 text-ink-secondary font-mono">
												{inv.recipient_email || '—'}
											</td>
											<td class="px-4 py-3">
												<span class="inline-flex px-2 py-0.5 rounded-full text-[11px] font-semibold {statusBadgeClass(inv.status)}">
													{inv.status}
												</span>
											</td>
											<td class="px-4 py-3 text-ink-secondary">
												{new Date(inv.expires_at).toLocaleDateString()}
											</td>
											<td class="px-4 py-3 text-ink-secondary">
												{#if inv.redeemed_at}
													<span>{inv.redeemed_by_email || 'Redeemed'} · {new Date(inv.redeemed_at).toLocaleDateString()}</span>
												{:else}
													—
												{/if}
											</td>
											<td class="px-4 py-3 text-right">
												{#if inv.status === 'ACTIVE'}
													<button
														type="button"
														disabled={revokingInviteId === inv.id}
														onclick={() => void handleRevokeInvite(inv.id)}
														data-testid="revoke-invite-{inv.id}"
														class="rounded-md border border-status-danger/40 px-2.5 py-1 text-[11px] font-semibold text-status-danger hover:bg-status-danger-bg disabled:opacity-50"
													>
														{revokingInviteId === inv.id ? 'Revoking...' : 'Revoke'}
													</button>
												{:else}
													<span class="text-[11px] text-ink-secondary">—</span>
												{/if}
											</td>
										</tr>
									{/each}
								{/if}
							</tbody>
						</table>
					</div>
				</section>
			</div>
		</div>

		<!-- Tab 2: Users & Workspaces -->
		<div role="tabpanel" aria-labelledby="admin-tab-users" hidden={activeTab !== 'users'}>
			<div class="space-y-6">
				<section class="rounded-xl border border-border bg-surface overflow-hidden">
					<div class="px-5 py-3.5 border-b border-border flex items-center justify-between">
						<div>
							<h3 class="text-sm font-semibold text-ink-primary">Platform Users</h3>
							<p class="text-[11px] text-ink-secondary">
								Account lifecycle synchronized with Authentik. Disabling revokes active sessions immediately.
							</p>
						</div>
						<span class="text-xs text-ink-secondary">{users.length} users</span>
					</div>

					<div class="overflow-x-auto">
						<table class="w-full text-left text-xs">
							<thead class="bg-subtle text-ink-secondary border-b border-border">
								<tr>
									<th class="px-4 py-2.5 font-medium">User</th>
									<th class="px-4 py-2.5 font-medium">Status</th>
									<th class="px-4 py-2.5 font-medium">Workspaces</th>
									<th class="px-4 py-2.5 font-medium">Last Login</th>
									<th class="px-4 py-2.5 font-medium text-right">Actions</th>
								</tr>
							</thead>
							<tbody class="divide-y divide-border">
								{#if users.length === 0}
									<tr>
										<td colspan="5" class="px-4 py-6 text-center text-ink-secondary">
											No platform users registered yet.
										</td>
									</tr>
								{:else}
									{#each users as user (user.user_id)}
										{@const isSelf = auth.user?.id === user.user_id}
										<tr data-testid="user-row-{user.user_id}">
											<td class="px-4 py-3">
												<div class="font-medium text-ink-primary">{user.display_name || user.email}</div>
												<div class="text-[11px] text-ink-secondary font-mono">{user.email}</div>
											</td>
											<td class="px-4 py-3">
												<span class="inline-flex px-2 py-0.5 rounded-full text-[11px] font-semibold {user.is_active ? 'bg-status-good-bg text-status-good' : 'bg-status-danger-bg text-status-danger'}">
													{user.is_active ? 'Active' : 'Disabled'}
												</span>
											</td>
											<td class="px-4 py-3 text-ink-secondary">
												{user.owned_workspace_count} owned · {user.member_workspace_count} shared
											</td>
											<td class="px-4 py-3 text-ink-secondary">
												{user.last_login_at ? new Date(user.last_login_at).toLocaleString() : 'Never'}
											</td>
											<td class="px-4 py-3 text-right space-x-2 whitespace-nowrap">
												<button
													type="button"
													disabled={isSelf || busyUserId === user.user_id}
													onclick={() => void handleToggleUserStatus(user)}
													data-testid="toggle-user-{user.user_id}"
													class="rounded-md border border-border bg-subtle px-2.5 py-1 text-[11px] font-semibold text-ink-primary hover:bg-surface-hover disabled:opacity-40"
												>
													{user.is_active ? 'Disable' : 'Enable'}
												</button>
												<button
													type="button"
													disabled={isSelf || busyUserId === user.user_id}
													onclick={() => openDeleteModal(user)}
													data-testid="delete-user-{user.user_id}"
													class="rounded-md border border-status-danger/40 px-2.5 py-1 text-[11px] font-semibold text-status-danger hover:bg-status-danger-bg disabled:opacity-40"
												>
													Delete
												</button>
											</td>
										</tr>
									{/each}
								{/if}
							</tbody>
						</table>
					</div>
				</section>

				<section class="rounded-xl border border-border bg-surface overflow-hidden">
					<div class="px-5 py-3.5 border-b border-border flex items-center justify-between">
						<div>
							<h3 class="text-sm font-semibold text-ink-primary">Workspaces (Metadata Only)</h3>
							<p class="text-[11px] text-ink-secondary">
								Privacy-enforced view: zero visibility into accounts, balances, categories, or transactions.
							</p>
						</div>
						<span class="text-xs text-ink-secondary">{workspaces.length} workspaces</span>
					</div>

					<div class="overflow-x-auto">
						<table class="w-full text-left text-xs">
							<thead class="bg-subtle text-ink-secondary border-b border-border">
								<tr>
									<th class="px-4 py-2.5 font-medium">Workspace</th>
									<th class="px-4 py-2.5 font-medium">Owner</th>
									<th class="px-4 py-2.5 font-medium">Members</th>
									<th class="px-4 py-2.5 font-medium">SimpleFIN Status</th>
									<th class="px-4 py-2.5 font-medium">Last Synced</th>
									<th class="px-4 py-2.5 font-medium text-right">Actions</th>
								</tr>
							</thead>
							<tbody class="divide-y divide-border">
								{#if workspaces.length === 0}
									<tr>
										<td colspan="6" class="px-4 py-6 text-center text-ink-secondary">
											No workspaces found.
										</td>
									</tr>
								{:else}
									{#each workspaces as ws (ws.workspace_id)}
										<tr>
											<td class="px-4 py-3 font-medium text-ink-primary">{ws.workspace_name}</td>
											<td class="px-4 py-3 font-mono text-ink-secondary">{ws.owner_email || '—'}</td>
											<td class="px-4 py-3 text-ink-secondary">{ws.member_count}</td>
											<td class="px-4 py-3">
												<span class="inline-flex px-2 py-0.5 rounded-full text-[11px] font-semibold {statusBadgeClass(ws.simplefin_status)}">
													{ws.simplefin_status}
												</span>
												{#if ws.simplefin_error}
													<div class="text-[11px] text-status-danger mt-1">{ws.simplefin_error}</div>
												{/if}
											</td>
											<td class="px-4 py-3 text-ink-secondary">
												{ws.simplefin_last_synced_at ? new Date(ws.simplefin_last_synced_at).toLocaleString() : '—'}
											</td>
											<td class="px-4 py-3 text-right">
												<button
													type="button"
													data-testid="delete-workspace-{ws.workspace_id}"
													onclick={() => openDeleteWorkspaceModal(ws)}
													class="rounded-md border border-status-danger/40 px-2.5 py-1 text-[11px] font-medium text-status-danger hover:bg-status-danger/10"
												>
													Delete
												</button>
											</td>
										</tr>
									{/each}
								{/if}
							</tbody>
						</table>
					</div>
				</section>
			</div>
		</div>

		<!-- Tab 3: Plaid Management -->
		<div role="tabpanel" aria-labelledby="admin-tab-plaid" hidden={activeTab !== 'plaid'}>
			<div class="space-y-6">
				{#if !plaidOverview}
					<div class="rounded-xl border border-border bg-surface p-5 text-xs text-ink-secondary">
						Plaid overview is unavailable.
					</div>
				{:else}
					<section
						data-testid="admin-plaid-usage-card"
						class="rounded-xl border border-border bg-surface p-5 space-y-4"
					>
						<div class="flex flex-wrap items-center justify-between gap-3">
							<div>
								<h3 class="text-sm font-semibold text-ink-primary">Plaid System Usage &amp; Plan</h3>
								<p class="text-xs text-ink-secondary mt-0.5">
									Server credentials:
									<span class="font-semibold text-ink-primary">
										{plaidOverview.configured ? `Configured (${plaidOverview.env})` : 'Not configured'}
									</span>
								</p>
							</div>
							<span
								data-testid="plaid-mode-badge"
								class="inline-flex px-2.5 py-1 rounded-full text-[11px] font-semibold {plaidOverview.is_trial_mode
									? 'bg-status-warn-bg text-status-warn'
									: 'bg-status-good-bg text-status-good'}"
							>
								{plaidOverview.is_trial_mode ? 'Trial Mode' : 'Paid Mode'}
							</span>
						</div>

						{#if plaidOverview.is_trial_mode && plaidOverview.lifetime_items_created >= Math.max(1, plaidOverview.global_item_limit - 2)}
							<div
								data-testid="plaid-trial-warning-banner"
								role="alert"
								class="rounded-lg border border-status-warn/40 bg-status-warn-bg px-3.5 py-2.5 text-xs text-status-warn font-medium"
							>
								Approaching Plaid Trial cap: {plaidOverview.lifetime_items_created} / {plaidOverview.global_item_limit} lifetime slots consumed.
								Removing an Item does not refund a Trial slot — use Update Mode for re-authentication.
							</div>
						{/if}

						<div class="grid grid-cols-1 sm:grid-cols-3 gap-4">
							<div class="rounded-lg border border-border bg-subtle p-3.5">
								<p class="text-[11px] text-ink-secondary">Active Connections</p>
								<p data-testid="plaid-active-count" class="text-xl font-bold font-mono text-ink-primary mt-1">
									{plaidOverview.active_items_count}
								</p>
							</div>
							<div class="rounded-lg border border-border bg-subtle p-3.5">
								<p class="text-[11px] text-ink-secondary">Trial Slots Consumed (Lifetime)</p>
								<p data-testid="plaid-lifetime-count" class="text-xl font-bold font-mono text-ink-primary mt-1">
									{plaidOverview.lifetime_items_created} / {plaidOverview.global_item_limit}
								</p>
							</div>
							<form onsubmit={handleSavePlaidSettings} class="rounded-lg border border-border bg-subtle p-3.5 space-y-2">
								<div class="flex items-center justify-between gap-2">
									<label class="inline-flex items-center gap-1.5 text-[11px] font-medium text-ink-primary">
										<input
											type="checkbox"
											bind:checked={plaidTrialModeInput}
											class="rounded border-border"
										/>
										Trial Mode
									</label>
									<div class="flex items-center gap-1.5">
										<label for="plaid-global-limit" class="text-[11px] text-ink-secondary">Cap</label>
										<input
											id="plaid-global-limit"
											type="number"
											min="0"
											bind:value={plaidGlobalLimitInput}
											class="w-16 rounded border border-border bg-surface px-2 py-1 text-xs font-mono text-ink-primary"
										/>
									</div>
								</div>
								<button
									type="submit"
									disabled={savingPlaidSettings}
									class="w-full rounded-md bg-accent-primary text-accent-primary-text px-2.5 py-1 text-[11px] font-semibold hover:opacity-90 disabled:opacity-50"
								>
									{savingPlaidSettings ? 'Saving...' : 'Save System Limits'}
								</button>
							</form>
						</div>
					</section>

					<section class="rounded-xl border border-border bg-surface overflow-hidden">
						<div class="px-5 py-3.5 border-b border-border flex items-center justify-between">
							<h3 class="text-sm font-semibold text-ink-primary">Workspace Plaid Quotas &amp; Connections</h3>
							<span class="text-xs text-ink-secondary">{plaidOverview.workspaces.length} workspaces</span>
						</div>

						<div class="overflow-x-auto">
							<table class="w-full text-left text-xs">
								<thead class="bg-subtle text-ink-secondary border-b border-border">
									<tr>
										<th class="px-4 py-2.5 font-medium">Workspace</th>
										<th class="px-4 py-2.5 font-medium">Plaid Enabled</th>
										<th class="px-4 py-2.5 font-medium">Allowed Items</th>
										<th class="px-4 py-2.5 font-medium">In Use</th>
										<th class="px-4 py-2.5 font-medium">Connected Institutions</th>
									</tr>
								</thead>
								<tbody class="divide-y divide-border">
									{#if plaidOverview.workspaces.length === 0}
										<tr>
											<td colspan="5" class="px-4 py-6 text-center text-ink-secondary">
												No non-demo workspaces found.
											</td>
										</tr>
									{:else}
										{#each plaidOverview.workspaces as ws (ws.workspace_id)}
											<tr data-testid="plaid-ws-row-{ws.workspace_id}">
												<td class="px-4 py-3">
													<p class="font-medium text-ink-primary">{ws.workspace_name}</p>
													<p class="text-[11px] font-mono text-ink-secondary">{ws.owner_email || '—'}</p>
												</td>
												<td class="px-4 py-3">
													<div class="space-y-1">
														<button
															type="button"
															role="switch"
															aria-checked={ws.plaid_enabled}
															aria-label="Toggle Plaid access for {ws.workspace_name}"
															disabled={busyPlaidWorkspaceId === ws.workspace_id}
															onclick={() =>
																void handleUpdatePlaidQuota(
																	ws,
																	!ws.plaid_enabled,
																	ws.max_allowed_items
																)}
															data-testid="plaid-enable-toggle-{ws.workspace_id}"
															class="inline-flex items-center gap-2 rounded-full px-2 py-1 text-[11px] font-semibold border cursor-pointer transition-colors disabled:opacity-50 {ws.plaid_enabled
																? 'bg-status-good-bg text-status-good border-status-good/40 hover:opacity-90'
																: 'bg-subtle text-ink-secondary border-border hover:border-ink-muted'}"
														>
															<span
																aria-hidden="true"
																class="relative inline-flex h-4 w-7 shrink-0 items-center rounded-full transition-colors {ws.plaid_enabled
																	? 'bg-status-good'
																	: 'bg-ink-muted/40'}"
															>
																<span
																	class="inline-block h-3 w-3 rounded-full bg-white shadow-xs transition-transform {ws.plaid_enabled
																		? 'translate-x-3.5'
																		: 'translate-x-0.5'}"
																></span>
															</span>
															<span>{ws.plaid_enabled ? 'Enabled' : 'Disabled'}</span>
														</button>
														{#if !ws.plaid_enabled && ws.max_allowed_items > 0}
															<p class="text-[10px] text-status-warn">
																Click switch to enable access
															</p>
														{/if}
													</div>
												</td>
												<td class="px-4 py-3">
													<div class="inline-flex items-center gap-1">
														<button
															type="button"
															aria-label="Decrease allowed items for {ws.workspace_name}"
															disabled={busyPlaidWorkspaceId === ws.workspace_id || ws.max_allowed_items <= 0}
															onclick={() =>
																void handleUpdatePlaidQuota(
																	ws,
																	ws.plaid_enabled,
																	Math.max(0, ws.max_allowed_items - 1)
																)}
															class="rounded border border-border px-2 py-0.5 text-xs hover:bg-surface-hover disabled:opacity-40"
														>
															-
														</button>
														<span class="w-8 text-center font-mono font-semibold text-ink-primary">
															{ws.max_allowed_items}
														</span>
														<button
															type="button"
															aria-label="Increase allowed items for {ws.workspace_name}"
															disabled={busyPlaidWorkspaceId === ws.workspace_id}
															onclick={() =>
																void handleUpdatePlaidQuota(
																	ws,
																	ws.plaid_enabled,
																	ws.max_allowed_items + 1
																)}
															class="rounded border border-border px-2 py-0.5 text-xs hover:bg-surface-hover disabled:opacity-40"
														>
															+
														</button>
													</div>
												</td>
												<td class="px-4 py-3 font-mono text-ink-primary">
													{ws.active_items_count} / {ws.max_allowed_items}
												</td>
												<td class="px-4 py-3">
													{#if ws.items.length === 0}
														<span class="text-ink-muted">—</span>
													{:else}
														<div class="flex flex-wrap gap-1.5">
															{#each ws.items as item (item.id)}
																<div
																	data-testid="plaid-item-chip-{item.id}"
																	class="inline-flex items-center gap-1.5 rounded-full border border-border bg-subtle px-2.5 py-0.5 text-[11px]"
																>
																	<span class="font-medium text-ink-primary">{item.institution_name}</span>
																	<span
																		class="rounded-full px-1.5 py-0.2 text-[10px] font-semibold {item.status === 'active'
																			? 'bg-status-good-bg text-status-good'
																			: item.status === 'login_required'
																				? 'bg-status-warn-bg text-status-warn'
																				: 'bg-status-danger-bg text-status-danger'}"
																	>
																		{item.status}
																	</span>
																	{#if item.status !== 'removed'}
																		<button
																			type="button"
																			data-testid="plaid-revoke-btn-{item.id}"
																			onclick={() => openRevokePlaidModal(item)}
																			class="text-[10px] font-semibold text-status-danger hover:underline ml-0.5"
																		>
																			Revoke
																		</button>
																	{/if}
																</div>
															{/each}
														</div>
													{/if}
												</td>
											</tr>
										{/each}
									{/if}
								</tbody>
							</table>
						</div>
					</section>
				{/if}
			</div>
		</div>

		<!-- Tab 4: Stripe Financial Connections -->
		<div role="tabpanel" aria-labelledby="admin-tab-stripe" hidden={activeTab !== 'stripe'}>
			<div class="space-y-6">
				{#if !stripeOverview}
					<div class="rounded-xl border border-border bg-surface p-6 text-xs text-ink-secondary">
						Stripe overview is unavailable.
					</div>
				{:else}
					{#if stripeActionBanner}
						<div
							data-testid="stripe-action-banner"
							class="rounded-xl border border-status-good/40 bg-status-good-bg px-4 py-2.5 text-xs font-medium text-status-good flex items-center justify-between gap-2"
						>
							<span>{stripeActionBanner}</span>
							<button
								type="button"
								onclick={() => (stripeActionBanner = null)}
								class="text-[11px] underline opacity-80 hover:opacity-100"
							>
								Dismiss
							</button>
						</div>
					{/if}
					<section data-testid="admin-stripe-usage-card" class="rounded-xl border border-border bg-surface p-5 space-y-4">
						<div class="flex flex-wrap items-center justify-between gap-3">
							<div>
								<h3 class="text-sm font-semibold text-ink-primary">Stripe Financial Connections Usage</h3>
								<p class="text-[11px] text-ink-secondary">
									Status:
									<span class="font-medium text-ink-primary">
										{stripeOverview.configured ? 'Configured' : 'Not configured'}
									</span>
								</p>
							</div>
						</div>

						<div class="grid grid-cols-1 sm:grid-cols-3 gap-3">
							<div class="rounded-lg border border-border bg-subtle p-3.5">
								<p class="text-[11px] text-ink-secondary">Active Connected Institutions</p>
								<p data-testid="stripe-active-institutions-count" class="text-xl font-bold font-mono text-ink-primary mt-1">
									{stripeOverview.active_institutions_count}
								</p>
								<p class="text-[10px] text-ink-secondary mt-0.5">$0.30 / institution / mo</p>
							</div>
							<div class="rounded-lg border border-border bg-subtle p-3.5">
								<p class="text-[11px] text-ink-secondary">Balance Refreshes (This Month)</p>
								<p data-testid="stripe-balance-refreshes-count" class="text-xl font-bold font-mono text-ink-primary mt-1">
									{stripeOverview.balance_refreshes_this_month ?? 0}
								</p>
								<p class="text-[10px] text-ink-secondary mt-0.5">$0.10 / billable refresh</p>
							</div>
							<div class="rounded-lg border border-border bg-subtle p-3.5">
								<p class="text-[11px] text-ink-secondary">Estimated Monthly Cost</p>
								<p data-testid="stripe-estimated-monthly-cost" class="text-xl font-bold font-mono text-ink-primary mt-1">
									${stripeOverview.estimated_monthly_cost_usd.toFixed(2)}
								</p>
								<p class="text-[10px] text-ink-secondary mt-0.5 font-mono">
									${(stripeOverview.estimated_institution_cost_usd ?? stripeOverview.active_institutions_count * 0.3).toFixed(2)} inst + ${(stripeOverview.estimated_refresh_cost_usd ?? 0).toFixed(2)} refreshes
								</p>
							</div>
						</div>
					</section>

					<section class="rounded-xl border border-border bg-surface overflow-hidden">
						<div class="px-5 py-3.5 border-b border-border flex items-center justify-between">
							<h3 class="text-sm font-semibold text-ink-primary">Workspace Stripe Quotas &amp; Connections</h3>
							<span class="text-xs text-ink-secondary">{stripeOverview.workspaces.length} workspaces</span>
						</div>

						<div class="overflow-x-auto">
							<table class="w-full text-left text-xs">
								<thead class="bg-subtle text-ink-secondary border-b border-border">
									<tr>
										<th class="px-4 py-2.5 font-medium">Workspace</th>
										<th class="px-4 py-2.5 font-medium">Stripe Enabled</th>
										<th class="px-4 py-2.5 font-medium">Max Institutions</th>
										<th class="px-4 py-2.5 font-medium">In Use</th>
										<th class="px-4 py-2.5 font-medium">Refreshes (Mo)</th>
										<th class="px-4 py-2.5 font-medium">Connected Accounts</th>
									</tr>
								</thead>
								<tbody class="divide-y divide-border">
									{#if stripeOverview.workspaces.length === 0}
										<tr>
											<td colspan="6" class="px-4 py-6 text-center text-ink-secondary">
												No non-demo workspaces found.
											</td>
										</tr>
									{:else}
										{#each stripeOverview.workspaces as ws (ws.workspace_id)}
											<tr data-testid="stripe-ws-row-{ws.workspace_id}">
												<td class="px-4 py-3">
													<p class="font-medium text-ink-primary">{ws.workspace_name}</p>
													<p class="text-[11px] font-mono text-ink-secondary">{ws.owner_email || '—'}</p>
												</td>
												<td class="px-4 py-3">
													<button
														type="button"
														role="switch"
														aria-checked={ws.stripe_enabled}
														aria-label="Toggle Stripe access for {ws.workspace_name}"
														disabled={busyStripeWorkspaceId === ws.workspace_id}
														onclick={() =>
															void handleUpdateStripeQuota(
																ws,
																!ws.stripe_enabled,
																ws.stripe_max_connections
															)}
														data-testid="stripe-enable-toggle-{ws.workspace_id}"
														class="inline-flex items-center gap-2 rounded-full px-2 py-1 text-[11px] font-semibold border cursor-pointer transition-colors disabled:opacity-50 {ws.stripe_enabled
															? 'bg-status-good-bg text-status-good border-status-good/40 hover:opacity-90'
															: 'bg-subtle text-ink-secondary border-border hover:border-ink-muted'}"
													>
														<span
															aria-hidden="true"
															class="relative inline-flex h-4 w-7 shrink-0 items-center rounded-full transition-colors {ws.stripe_enabled
																? 'bg-status-good'
																: 'bg-ink-muted/40'}"
														>
															<span
																class="inline-block h-3 w-3 rounded-full bg-white shadow-xs transition-transform {ws.stripe_enabled
																	? 'translate-x-3.5'
																	: 'translate-x-0.5'}"
															></span>
														</span>
														<span>{ws.stripe_enabled ? 'Enabled' : 'Disabled'}</span>
													</button>
												</td>
												<td class="px-4 py-3">
													<div class="inline-flex items-center gap-1.5">
														<button
															type="button"
															aria-label="Decrease max Stripe connections for {ws.workspace_name}"
															disabled={busyStripeWorkspaceId === ws.workspace_id || ws.stripe_max_connections <= 0}
															onclick={() =>
																void handleUpdateStripeQuota(
																	ws,
																	ws.stripe_enabled,
																	ws.stripe_max_connections - 1
																)}
															class="rounded border border-border px-2 py-0.5 text-xs hover:bg-surface-hover disabled:opacity-40"
														>
															−
														</button>
														<span class="w-6 text-center font-mono text-ink-primary">
															{ws.stripe_max_connections}
														</span>
														<button
															type="button"
															aria-label="Increase max Stripe connections for {ws.workspace_name}"
															disabled={busyStripeWorkspaceId === ws.workspace_id}
															onclick={() =>
																void handleUpdateStripeQuota(
																	ws,
																	ws.stripe_enabled,
																	ws.stripe_max_connections + 1
																)}
															class="rounded border border-border px-2 py-0.5 text-xs hover:bg-surface-hover disabled:opacity-40"
														>
															+
														</button>
													</div>
												</td>
												<td class="px-4 py-3 font-mono text-ink-primary">
													{ws.active_institutions_count} / {ws.stripe_max_connections}
												</td>
												<td data-testid="stripe-ws-refreshes-{ws.workspace_id}" class="px-4 py-3 font-mono text-ink-primary">
													{ws.balance_refreshes_this_month ?? 0}
												</td>
												<td class="px-4 py-3">
													{#if ws.accounts.length === 0}
														<span class="text-ink-muted">—</span>
													{:else}
														<div class="flex flex-wrap gap-1.5">
															{#each activeStripeAccountsFor(ws) as acct (acct.id)}
																<div
																	data-testid="stripe-account-chip-{acct.id}"
																	class="inline-flex items-center gap-1.5 rounded-full border border-border bg-subtle px-2.5 py-0.5 text-[11px]"
																>
																	<span class="font-medium text-ink-primary">
																		{acct.institution_name} · {acct.display_name}
																	</span>
																	<span
																		class="rounded-full px-1.5 py-0.2 text-[10px] font-semibold {acct.status === 'active'
																			? 'bg-status-good-bg text-status-good'
																			: acct.status === 'upcoming_deactivation'
																				? 'bg-status-warn-bg text-status-warn'
																				: 'bg-status-danger-bg text-status-danger'}"
																	>
																		{acct.status}
																	</span>
																	{#if acct.status === 'active' || acct.status === 'upcoming_deactivation'}
																		<button
																			type="button"
																			data-testid="stripe-refresh-balance-btn-{acct.id}"
																			disabled={refreshingStripeAccountId === acct.id}
																			onclick={() => void handleRefreshStripeBalance(acct)}
																			title={acct.last_balance_refreshed_at
																				? `Refresh balance ($0.10/call). Last refreshed ${new Date(acct.last_balance_refreshed_at).toLocaleString()}`
																				: 'Refresh balance ($0.10/call)'}
																			class="text-[10px] font-semibold text-accent-pop hover:underline disabled:opacity-50 ml-0.5"
																		>
																			{refreshingStripeAccountId === acct.id ? 'Refreshing...' : 'Refresh Balance'}
																		</button>
																	{/if}
																	<button
																		type="button"
																		data-testid="stripe-disconnect-btn-{acct.id}"
																		onclick={() => openDisconnectStripeModal(acct)}
																		class="text-[10px] font-semibold text-status-danger hover:underline ml-0.5"
																	>
																		Disconnect
																	</button>
																</div>
															{/each}
															{#if removedStripeAccountsFor(ws).length > 0}
																<button
																	type="button"
																	data-testid="stripe-toggle-removed-{ws.workspace_id}"
																	onclick={() =>
																		(showRemovedStripeAccounts[ws.workspace_id] =
																			!showRemovedStripeAccounts[ws.workspace_id])}
																	class="inline-flex items-center rounded-full border border-dashed border-border px-2.5 py-0.5 text-[11px] text-ink-secondary hover:bg-surface-hover"
																>
																	{showRemovedStripeAccounts[ws.workspace_id]
																		? 'Hide removed'
																		: `Show ${removedStripeAccountsFor(ws).length} removed`}
																</button>
															{/if}
															{#if showRemovedStripeAccounts[ws.workspace_id]}
																{#each removedStripeAccountsFor(ws) as acct (acct.id)}
																	<div
																		data-testid="stripe-account-chip-{acct.id}"
																		class="inline-flex items-center gap-1.5 rounded-full border border-dashed border-border bg-subtle px-2.5 py-0.5 text-[11px] opacity-70"
																	>
																		<span class="font-medium text-ink-secondary">
																			{acct.institution_name} · {acct.display_name}
																		</span>
																		<span
																			class="rounded-full bg-subtle px-1.5 py-0.2 text-[10px] font-semibold text-ink-muted"
																		>
																			removed
																		</span>
																	</div>
																{/each}
															{/if}
														</div>
													{/if}
												</td>
											</tr>
										{/each}
									{/if}
								</tbody>
							</table>
						</div>
					</section>

					<section class="rounded-xl border border-border bg-surface overflow-hidden">
						<div class="px-5 py-3.5 border-b border-border flex items-center justify-between">
							<div>
								<h3 class="text-sm font-semibold text-ink-primary">Monthly Usage History (Last 6 Months)</h3>
								<p class="text-[11px] text-ink-secondary">
									Estimated platform spend combining active institutions ($0.30/mo) and billable balance refreshes ($0.10/call).
								</p>
							</div>
						</div>

						<div class="overflow-x-auto">
							<table data-testid="stripe-monthly-history-table" class="w-full text-left text-xs">
								<thead class="bg-subtle text-ink-secondary border-b border-border">
									<tr>
										<th class="px-4 py-2.5 font-medium">Month (UTC)</th>
										<th class="px-4 py-2.5 font-medium">Institutions</th>
										<th class="px-4 py-2.5 font-medium">Balance Refreshes</th>
										<th class="px-4 py-2.5 font-medium text-right">Estimated Spend</th>
									</tr>
								</thead>
								<tbody class="divide-y divide-border">
									{#if (stripeOverview.monthly_history ?? []).length === 0}
										<tr>
											<td colspan="4" class="px-4 py-6 text-center text-ink-secondary">
												No monthly usage history recorded yet.
											</td>
										</tr>
									{:else}
										{#each stripeOverview.monthly_history as hist (hist.year_month)}
											<tr data-testid="stripe-history-row-{hist.year_month}">
												<td class="px-4 py-2.5 font-mono font-medium text-ink-primary">
													{hist.year_month}
												</td>
												<td class="px-4 py-2.5 font-mono text-ink-primary">
													{hist.active_institutions_count}
													<span class="text-ink-secondary">(${hist.estimated_institution_cost_usd.toFixed(2)})</span>
												</td>
												<td class="px-4 py-2.5 font-mono text-ink-primary">
													{hist.balance_refresh_count}
													<span class="text-ink-secondary">(${hist.estimated_refresh_cost_usd.toFixed(2)})</span>
												</td>
												<td class="px-4 py-2.5 font-mono font-semibold text-ink-primary text-right">
													${hist.estimated_total_cost_usd.toFixed(2)}
												</td>
											</tr>
										{/each}
									{/if}
								</tbody>
							</table>
						</div>
					</section>
				{/if}
			</div>
		</div>

		<!-- Tab 5: Receipt Vision -->
		<div role="tabpanel" aria-labelledby="admin-tab-vision" hidden={activeTab !== 'vision'}>
			<div class="space-y-4">
				<section
					data-testid="admin-receipt-vision-card"
					class="rounded-xl border border-border bg-surface p-5 space-y-4"
				>
					<div class="flex flex-wrap items-center justify-between gap-3">
						<div>
							<h3 class="text-sm font-semibold text-ink-primary">Receipt Vision (Global)</h3>
							<p class="text-xs text-ink-secondary mt-0.5">
								When enabled, receipt photos and scanned PDFs are parsed by an OpenAI-compatible vision
								model first. Any outage, timeout, or invalid response falls back to the local
								OCR pipeline automatically.
							</p>
						</div>
						<span
							data-testid="vision-mode-badge"
							class="inline-flex px-2.5 py-1 rounded-full text-[11px] font-semibold {visionSettings?.enabled
								? 'bg-status-good-bg text-status-good'
								: 'bg-subtle text-ink-secondary border border-border'}"
						>
							{visionSettings?.enabled ? 'Vision Enabled' : 'Vision Disabled'}
						</span>
					</div>

					{#if visionError}
						<div role="alert" data-testid="vision-error-banner"
							class="rounded-lg border border-status-danger/40 bg-status-danger-bg px-3.5 py-2.5 text-xs text-status-danger font-medium">
							{visionError}
						</div>
					{/if}
					{#if visionBanner}
						<div data-testid="vision-banner"
							class="rounded-lg border border-status-good/40 bg-status-good-bg px-3.5 py-2.5 text-xs text-status-good font-medium">
							{visionBanner}
						</div>
					{/if}

					<form onsubmit={handleSaveVisionSettings} class="space-y-4">
						<!-- Step 1: Connection -->
						<div class="rounded-lg border border-border bg-subtle/40 p-4 space-y-3">
							<div class="flex items-center justify-between gap-2">
								<h4 class="text-xs font-semibold text-ink-primary">Step 1 — Connection</h4>
								<span class="text-[11px] text-ink-muted">Enter your OpenAI-compatible URL &amp; key, then load models</span>
							</div>

							<div class="grid grid-cols-1 sm:grid-cols-2 gap-4">
								<div class="space-y-1">
									<label for="vision-base-url" class="text-[11px] font-medium text-ink-secondary">
										OpenAI-compatible Base URL
									</label>
									<input
										id="vision-base-url"
										type="text"
										data-testid="vision-base-url-input"
										bind:value={visionBaseUrlInput}
										placeholder="https://vision.example.com/v1"
										class="w-full rounded-md border border-border bg-subtle px-2.5 py-1.5 text-xs font-mono text-ink-primary"
									/>
									<p class="text-[10px] text-ink-muted">
										Anything speaking the OpenAI chat/completions API (OpenAI, Ollama, vLLM, gateways).
									</p>
								</div>
								<div class="space-y-1">
									<label for="vision-api-key" class="text-[11px] font-medium text-ink-secondary">
										API Key
										{#if visionSettings?.has_api_key}
											<span data-testid="vision-key-configured" class="ml-1 text-status-good font-semibold">
												(configured)
											</span>
										{/if}
									</label>
									<input
										id="vision-api-key"
										type="password"
										data-testid="vision-api-key-input"
										bind:value={visionApiKeyInput}
										placeholder={visionSettings?.has_api_key ? '•••••••• (stored, replace to update)' : 'Optional'}
										autocomplete="off"
										class="w-full rounded-md border border-border bg-subtle px-2.5 py-1.5 text-xs font-mono text-ink-primary"
									/>
									<label class="inline-flex items-center gap-1.5 text-[10px] text-ink-secondary">
										<input
											type="checkbox"
											data-testid="vision-clear-key-toggle"
											bind:checked={visionClearKey}
											class="rounded border-border"
										/>
										Clear stored key on save
									</label>
								</div>
							</div>

							<div class="flex flex-wrap items-center gap-2">
								<button
									type="button"
									disabled={testingVision}
									onclick={handleTestVision}
									data-testid="vision-test-btn"
									class="rounded-md border border-border bg-subtle hover:bg-surface-hover px-3.5 py-1.5 text-xs font-medium text-ink-primary disabled:opacity-50 transition-colors"
								>
									{testingVision ? 'Testing…' : 'Test & Load Models'}
								</button>
								{#if visionTestResult}
									<span
										data-testid="vision-test-result"
										class="text-[11px] font-medium {visionTestResult.ok ? 'text-status-good' : 'text-status-danger'}"
									>
										{#if visionTestResult.ok}
											✓ Endpoint reachable
											{#if (visionTestResult.models?.length ?? 0) > 0}
												— {visionTestResult.models?.length} {visionTestResult.models?.length === 1 ? 'model' : 'models'} loaded
											{/if}
											{#if visionTestResult.model_found}— model found{/if}
										{:else}
											✗ {visionTestResult.error || 'Test failed'}
											{#if visionTestResult.status_code}({visionTestResult.status_code}){/if}
										{/if}
									</span>
								{/if}
							</div>
						</div>

						<!-- Step 2: Model & Options -->
						<div class="rounded-lg border border-border bg-subtle/40 p-4 space-y-3">
							<div class="flex items-center justify-between gap-2">
								<h4 class="text-xs font-semibold text-ink-primary">Step 2 — Model &amp; Options</h4>
								<span class="text-[11px] text-ink-muted">Select a discovered model or enter a custom ID</span>
							</div>

							<div class="grid grid-cols-1 sm:grid-cols-2 gap-4">
								<div class="space-y-1">
									<label for={visionAvailableModels.length > 0 && !visionCustomModelMode ? 'vision-model-select' : 'vision-model'} class="text-[11px] font-medium text-ink-secondary">
										Model
									</label>
									{#if visionAvailableModels.length > 0 && !visionCustomModelMode}
										<select
											id="vision-model-select"
											data-testid="vision-model-select"
											value={visionModelInput}
											onchange={handleVisionModelSelectChange}
											class="w-full rounded-md border border-border bg-subtle px-2.5 py-1.5 text-xs font-mono text-ink-primary"
										>
											{#each visionModelOptions as modelId}
												<option value={modelId}>{modelId}</option>
											{/each}
											<option value="__custom__">Custom model ID…</option>
										</select>
									{:else}
										<input
											id="vision-model"
											type="text"
											data-testid="vision-model-input"
											bind:value={visionModelInput}
											placeholder="gpt-4o-mini"
											class="w-full rounded-md border border-border bg-subtle px-2.5 py-1.5 text-xs font-mono text-ink-primary"
										/>
										{#if visionAvailableModels.length > 0}
											<button
												type="button"
												data-testid="vision-model-use-list-btn"
												onclick={() => (visionCustomModelMode = false)}
												class="text-[10px] text-accent-primary hover:underline"
											>
												Choose from loaded models ({visionAvailableModels.length})
											</button>
										{/if}
									{/if}
								</div>
								<div class="space-y-1">
									<label for="vision-timeout" class="text-[11px] font-medium text-ink-secondary">
										Timeout (seconds, 5–300)
									</label>
									<input
										id="vision-timeout"
										type="number"
										min="5"
										max="300"
										data-testid="vision-timeout-input"
										bind:value={visionTimeoutInput}
										class="w-28 rounded-md border border-border bg-subtle px-2.5 py-1.5 text-xs font-mono text-ink-primary"
									/>
								</div>
							</div>

							<div class="flex flex-wrap items-center justify-between gap-3 pt-1">
								<label class="inline-flex items-center gap-2 text-xs font-medium text-ink-primary">
									<input
										type="checkbox"
										data-testid="vision-enabled-toggle"
										bind:checked={visionEnabledInput}
										class="rounded border-border"
									/>
									Enable vision LLM parsing
								</label>

								<button
									type="submit"
									disabled={savingVision}
									data-testid="vision-save-btn"
									class="rounded-md bg-accent-primary text-accent-primary-text px-3.5 py-1.5 text-xs font-semibold hover:opacity-90 disabled:opacity-50"
								>
									{savingVision ? 'Saving…' : 'Save'}
								</button>
							</div>
						</div>
					</form>
				</section>
			</div>
		</div>

		<!-- Tab 6: System Health -->
		<div role="tabpanel" aria-labelledby="admin-tab-health" hidden={activeTab !== 'health'}>
			<div class="space-y-6">
				<div class="flex flex-wrap items-center justify-between gap-3">
					<div class="flex flex-wrap items-center gap-2.5">
						<span class="text-sm font-semibold text-ink-primary">Overall Status</span>
						{#if health}
							<span
								data-testid="health-overall-status"
								class="inline-flex px-2.5 py-0.5 rounded-full text-xs font-semibold uppercase {statusBadgeClass(health.status)}"
							>
								{health.status}
							</span>
						{/if}
						<span class="text-xs font-mono text-ink-secondary">
							Version {appVersion}
						</span>
						{#if health?.runtime}
							<span class="text-xs font-mono text-ink-secondary">
								· Uptime {formatUptime(health.runtime.uptime_seconds)}
							</span>
							<span class="text-xs font-mono text-ink-secondary">
								· {health.runtime.goroutines} goroutines · {health.runtime.heap_alloc_mb.toFixed(1)} MB heap
							</span>
						{/if}
					</div>
					<button
						type="button"
						disabled={healthLoading}
						onclick={() => void refreshHealth()}
						class="rounded-lg border border-border bg-surface px-3 py-1.5 text-xs font-semibold text-ink-primary hover:bg-surface-hover disabled:opacity-50"
					>
						{healthLoading ? 'Refreshing...' : 'Refresh'}
					</button>
				</div>

				{#if health?.integrations}
					<div class="flex flex-wrap items-center gap-2 text-[11px]">
						<span class="font-medium text-ink-secondary">Integrations:</span>
						{#each [
							['SimpleFIN', health.integrations.simplefin],
							['Plaid', health.integrations.plaid],
							['Stripe', health.integrations.stripe],
							['Resend', health.integrations.resend],
							['Web Push', health.integrations.web_push],
							['Receipts', health.integrations.receipts]
						] as [label, enabled]}
							<span
								class="inline-flex items-center gap-1 px-2 py-0.5 rounded-full font-medium {enabled
									? 'bg-status-good-bg text-status-good'
									: 'bg-subtle text-ink-secondary'}"
							>
								{label}: {enabled ? 'On' : 'Off'}
							</span>
						{/each}
					</div>
				{/if}

				{#if health}
					{@const totalFailedWorkflows =
						health.temporal_workflows_24h.failed_bank_syncs +
						(health.temporal_workflows_24h.failed_plaid_syncs ?? 0) +
						(health.temporal_workflows_24h.failed_stripe_syncs ?? 0) +
						health.temporal_workflows_24h.failed_receipt_workflows +
						(health.temporal_workflows_24h.failed_invite_emails ?? 0) +
						(health.temporal_workflows_24h.other ?? 0)}
					{@const bankIssues = health.bank_providers?.issues ?? health.simplefin.stale_or_errored.map((s) => ({
						provider: 'simplefin',
						workspace_id: s.workspace_id,
						workspace_name: s.workspace_name,
						item_name: 'SimpleFIN Bridge',
						status: s.status,
						last_synced_at: s.last_synced_at,
						error_summary: s.error_summary
					}))}
					<div class="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-5 gap-4">
						<div class="rounded-xl border border-border bg-surface p-4 space-y-1.5">
							<div class="text-xs text-ink-secondary font-medium">PostgreSQL</div>
							<div class="flex items-center justify-between">
								<span class="inline-flex px-2 py-0.5 rounded-full text-[11px] font-semibold {statusBadgeClass(health.dependencies.postgres?.status || 'error')}">
									{health.dependencies.postgres?.status || 'unknown'}
								</span>
								<span class="text-xs font-mono text-ink-secondary">
									{health.dependencies.postgres?.latency_ms ?? 0} ms
								</span>
							</div>
							{#if health.postgres}
								<div class="text-[11px] text-ink-secondary font-mono">
									Pool {health.postgres.pool.acquired_conns}/{health.postgres.pool.max_conns} · Cache {(health.postgres.cache_hit_ratio * 100).toFixed(1)}%
								</div>
							{/if}
						</div>

						<div class="rounded-xl border border-border bg-surface p-4 space-y-1.5">
							<div class="text-xs text-ink-secondary font-medium">Temporal</div>
							<div class="flex items-center justify-between">
								<span class="inline-flex px-2 py-0.5 rounded-full text-[11px] font-semibold {statusBadgeClass(health.dependencies.temporal?.status || 'error')}">
									{health.dependencies.temporal?.status || 'unknown'}
								</span>
								<span class="text-xs font-mono text-ink-secondary">
									{health.dependencies.temporal?.latency_ms ?? 0} ms
								</span>
							</div>
							{#if health.task_queue}
								<div class="text-[11px] text-ink-secondary font-mono">
									Pollers: {health.task_queue.workflow_pollers} WF · {health.task_queue.activity_pollers} Act
								</div>
							{/if}
						</div>

						<div class="rounded-xl border border-border bg-surface p-4 space-y-1.5">
							<div class="text-xs text-ink-secondary font-medium">24h Workflow Failures</div>
							<div class="text-lg font-bold font-mono text-ink-primary">
								{totalFailedWorkflows}
							</div>
							<div class="text-[11px] text-ink-secondary">
								Sync: {health.temporal_workflows_24h.failed_bank_syncs +
									(health.temporal_workflows_24h.failed_plaid_syncs ?? 0) +
									(health.temporal_workflows_24h.failed_stripe_syncs ?? 0)} · Invite: {health.temporal_workflows_24h.failed_invite_emails ?? 0}
							</div>
						</div>

						<div class="rounded-xl border border-border bg-surface p-4 space-y-1.5">
							<div class="text-xs text-ink-secondary font-medium">API Latency ({health.api_metrics?.window_minutes ?? 15}m)</div>
							<div class="text-lg font-bold font-mono text-ink-primary">
								{health.api_metrics ? `${health.api_metrics.p95_ms.toFixed(0)} ms p95` : '—'}
							</div>
							<div class="text-[11px] text-ink-secondary font-mono">
								{#if health.api_metrics}
									p50 {health.api_metrics.p50_ms.toFixed(0)}ms · {health.api_metrics.total_requests} req · {health.api_metrics.error_5xx_count} 5xx
								{:else}
									No samples yet
								{/if}
							</div>
						</div>

						<div class="rounded-xl border border-border bg-surface p-4 space-y-1.5">
							<div class="text-xs text-ink-secondary font-medium">24h Resend Delivery</div>
							<div class="text-lg font-bold font-mono text-ink-primary">
								{health.outbound_email_24h.sent} sent / {health.outbound_email_24h.failed} failed
							</div>
							<div class="text-[11px] text-ink-secondary">
								{health.simplefin.configured_workspaces} SimpleFIN connections
							</div>
						</div>
					</div>

					<!-- Recent Failed Workflows (24h) -->
					{#if health.recent_failed_workflows}
						<section class="rounded-xl border border-border bg-surface overflow-hidden">
							<div class="px-5 py-3.5 border-b border-border flex items-center justify-between">
								<h3 class="text-sm font-semibold text-ink-primary">Recent Failed Workflows (24h)</h3>
								<span class="text-xs text-ink-secondary">{health.recent_failed_workflows.length} shown</span>
							</div>
							<div class="overflow-x-auto">
								<table class="w-full text-left text-xs">
									<thead class="bg-subtle text-ink-secondary border-b border-border">
										<tr>
											<th class="px-4 py-2.5 font-medium">Workflow</th>
											<th class="px-4 py-2.5 font-medium">Workspace</th>
											<th class="px-4 py-2.5 font-medium">Closed At</th>
											<th class="px-4 py-2.5 font-medium">Failure Reason</th>
										</tr>
									</thead>
									<tbody class="divide-y divide-border">
										{#if health.recent_failed_workflows.length === 0}
											<tr>
												<td colspan="4" class="px-4 py-6 text-center text-ink-secondary">
													No failed workflows in the last 24 hours.
												</td>
											</tr>
										{:else}
											{#each health.recent_failed_workflows as wf (wf.workflow_id + wf.run_id)}
												<tr>
													<td class="px-4 py-3">
														<div class="font-medium text-ink-primary">{wf.workflow_type}</div>
														<div class="font-mono text-[11px] text-ink-secondary truncate max-w-[240px]" title={wf.workflow_id}>
															{wf.workflow_id}
														</div>
													</td>
													<td class="px-4 py-3">
														{#if wf.workspace_name}
															<span class="font-medium text-ink-primary">{wf.workspace_name}</span>
														{:else if wf.workspace_id}
															<span class="inline-flex px-2 py-0.5 rounded-full text-[11px] font-semibold bg-status-warn-bg text-status-warn">
																Orphaned ({wf.workspace_id.slice(0, 8)})
															</span>
														{:else}
															<span class="text-ink-secondary">—</span>
														{/if}
													</td>
													<td class="px-4 py-3 text-ink-secondary whitespace-nowrap">
														{new Date(wf.close_time).toLocaleString()}
													</td>
													<td class="px-4 py-3 text-status-danger max-w-md break-words">
														{wf.error_message}
													</td>
												</tr>
											{/each}
										{/if}
									</tbody>
								</table>
							</div>
						</section>
					{/if}

					<!-- Temporal Schedules -->
					{#if health.schedules}
						<section class="rounded-xl border border-border bg-surface overflow-hidden">
							<div class="px-5 py-3.5 border-b border-border flex items-center justify-between">
								<h3 class="text-sm font-semibold text-ink-primary">Temporal Schedules</h3>
								<span class="text-xs text-ink-secondary">
									{health.schedules.filter((s) => s.orphaned).length} orphaned / {health.schedules.length} total
								</span>
							</div>
							<div class="overflow-x-auto">
								<table class="w-full text-left text-xs">
									<thead class="bg-subtle text-ink-secondary border-b border-border">
										<tr>
											<th class="px-4 py-2.5 font-medium">Schedule ID</th>
											<th class="px-4 py-2.5 font-medium">Workspace</th>
											<th class="px-4 py-2.5 font-medium">Last Run</th>
											<th class="px-4 py-2.5 font-medium">Next Run</th>
											<th class="px-4 py-2.5 font-medium">Status</th>
											<th class="px-4 py-2.5 font-medium text-right">Action</th>
										</tr>
									</thead>
									<tbody class="divide-y divide-border">
										{#if health.schedules.length === 0}
											<tr>
												<td colspan="6" class="px-4 py-6 text-center text-ink-secondary">
													No Temporal schedules registered.
												</td>
											</tr>
										{:else}
											{#each health.schedules as sched (sched.schedule_id)}
												<tr>
													<td class="px-4 py-3">
														<div class="font-mono text-[11px] text-ink-primary">{sched.schedule_id}</div>
														<div class="text-[11px] text-ink-secondary">{sched.workflow_type}</div>
													</td>
													<td class="px-4 py-3">
														{#if sched.workspace_name}
															<span class="font-medium text-ink-primary">{sched.workspace_name}</span>
														{:else if sched.orphaned}
															<span class="inline-flex px-2 py-0.5 rounded-full text-[11px] font-semibold bg-status-danger-bg text-status-danger">
																Orphaned / Deleted
															</span>
														{:else}
															<span class="text-ink-secondary">—</span>
														{/if}
													</td>
													<td class="px-4 py-3 text-ink-secondary whitespace-nowrap">
														{sched.last_run_at ? new Date(sched.last_run_at).toLocaleString() : 'Never'}
													</td>
													<td class="px-4 py-3 text-ink-secondary whitespace-nowrap">
														{sched.next_run_at ? new Date(sched.next_run_at).toLocaleString() : '—'}
													</td>
													<td class="px-4 py-3">
														{#if sched.orphaned}
															<span class="inline-flex px-2 py-0.5 rounded-full text-[11px] font-semibold bg-status-danger-bg text-status-danger">
																Orphaned
															</span>
														{:else if sched.paused}
															<span class="inline-flex px-2 py-0.5 rounded-full text-[11px] font-semibold bg-status-warn-bg text-status-warn">
																Paused
															</span>
														{:else}
															<span class="inline-flex px-2 py-0.5 rounded-full text-[11px] font-semibold bg-status-good-bg text-status-good">
																Active
															</span>
														{/if}
													</td>
													<td class="px-4 py-3 text-right">
														<button
															type="button"
															data-testid="delete-schedule-btn-{sched.schedule_id}"
															disabled={deletingScheduleId === sched.schedule_id}
															onclick={() => void handleDeleteSchedule(sched.schedule_id)}
															class="rounded-md border px-2.5 py-1 text-[11px] font-semibold disabled:opacity-50 {sched.orphaned
																? 'border-status-danger text-status-danger hover:bg-status-danger-bg'
																: 'border-border text-ink-secondary hover:bg-surface-hover'}"
														>
															{deletingScheduleId === sched.schedule_id ? 'Deleting...' : 'Delete'}
														</button>
													</td>
												</tr>
											{/each}
										{/if}
									</tbody>
								</table>
							</div>
						</section>
					{/if}

					<!-- Unified Bank Provider Health -->
					<section class="rounded-xl border border-border bg-surface overflow-hidden">
						<div class="px-5 py-3.5 border-b border-border flex flex-wrap items-center justify-between gap-2">
							<h3 class="text-sm font-semibold text-ink-primary">Bank Provider Health (SimpleFIN · Plaid · Stripe)</h3>
							{#if health.bank_providers?.summaries}
								<div class="flex flex-wrap items-center gap-2 text-[11px]">
									{#each health.bank_providers.summaries as sum (sum.provider)}
										<span class="inline-flex items-center gap-1 px-2 py-0.5 rounded-full border border-border bg-subtle text-ink-primary font-medium">
											<span class="uppercase">{sum.provider}</span>: {sum.active_items}/{sum.total_items} ok
											{#if sum.errored_items > 0}
												<span class="text-status-danger">· {sum.errored_items} err</span>
											{/if}
											{#if sum.stale_items > 0}
												<span class="text-status-warn">· {sum.stale_items} stale</span>
											{/if}
										</span>
									{/each}
								</div>
							{/if}
						</div>
						<div class="overflow-x-auto">
							<table class="w-full text-left text-xs">
								<thead class="bg-subtle text-ink-secondary border-b border-border">
									<tr>
										<th class="px-4 py-2.5 font-medium">Provider</th>
										<th class="px-4 py-2.5 font-medium">Workspace</th>
										<th class="px-4 py-2.5 font-medium">Connection</th>
										<th class="px-4 py-2.5 font-medium">Status</th>
										<th class="px-4 py-2.5 font-medium">Last Synced</th>
										<th class="px-4 py-2.5 font-medium">Error Summary</th>
									</tr>
								</thead>
								<tbody class="divide-y divide-border">
									{#if bankIssues.length === 0}
										<tr>
											<td colspan="6" class="px-4 py-6 text-center text-ink-secondary">
												All configured bank provider connections are healthy.
											</td>
										</tr>
									{:else}
										{#each bankIssues as item (item.provider + item.workspace_id + item.item_name)}
											<tr>
												<td class="px-4 py-3 uppercase font-mono text-[11px] font-semibold text-ink-primary">
													{item.provider}
												</td>
												<td class="px-4 py-3 font-medium text-ink-primary">{item.workspace_name}</td>
												<td class="px-4 py-3 text-ink-secondary">{item.item_name}</td>
												<td class="px-4 py-3">
													<span class="inline-flex px-2 py-0.5 rounded-full text-[11px] font-semibold {statusBadgeClass(item.status)}">
														{item.status}
													</span>
												</td>
												<td class="px-4 py-3 text-ink-secondary whitespace-nowrap">
													{item.last_synced_at ? new Date(item.last_synced_at).toLocaleString() : 'Never'}
												</td>
												<td class="px-4 py-3 text-status-danger">
													{item.error_summary || 'Last sync older than 12 hours'}
												</td>
											</tr>
										{/each}
									{/if}
								</tbody>
							</table>
						</div>
					</section>

					<!-- API Slowest Endpoints -->
					{#if health.api_metrics}
						<section class="rounded-xl border border-border bg-surface overflow-hidden">
							<div class="px-5 py-3.5 border-b border-border flex items-center justify-between">
								<h3 class="text-sm font-semibold text-ink-primary">
									API Slowest Endpoints (Last {health.api_metrics.window_minutes}m)
								</h3>
								<span class="text-xs font-mono text-ink-secondary">
									p50 {health.api_metrics.p50_ms.toFixed(1)}ms · p95 {health.api_metrics.p95_ms.toFixed(1)}ms · p99 {health.api_metrics.p99_ms.toFixed(1)}ms
								</span>
							</div>
							<div class="overflow-x-auto">
								<table class="w-full text-left text-xs">
									<thead class="bg-subtle text-ink-secondary border-b border-border">
										<tr>
											<th class="px-4 py-2.5 font-medium">Route</th>
											<th class="px-4 py-2.5 font-medium text-right">Requests</th>
											<th class="px-4 py-2.5 font-medium text-right">p95 (ms)</th>
											<th class="px-4 py-2.5 font-medium text-right">Max (ms)</th>
											<th class="px-4 py-2.5 font-medium text-right">5xx</th>
										</tr>
									</thead>
									<tbody class="divide-y divide-border">
										{#if health.api_metrics.slowest_routes.length === 0}
											<tr>
												<td colspan="5" class="px-4 py-6 text-center text-ink-secondary">
													No API request samples recorded in the current window.
												</td>
											</tr>
										{:else}
											{#each health.api_metrics.slowest_routes as rt (rt.method + rt.route)}
												<tr>
													<td class="px-4 py-3 font-mono text-[11px] text-ink-primary">
														<span class="font-semibold text-accent-pop mr-1.5">{rt.method}</span>{rt.route}
													</td>
													<td class="px-4 py-3 text-right font-mono text-ink-secondary">{rt.count}</td>
													<td class="px-4 py-3 text-right font-mono {rt.p95_ms >= 500 ? 'text-status-danger font-semibold' : 'text-ink-primary'}">
														{rt.p95_ms.toFixed(1)}
													</td>
													<td class="px-4 py-3 text-right font-mono text-ink-secondary">{rt.max_ms.toFixed(1)}</td>
													<td class="px-4 py-3 text-right font-mono {rt.error_5xx_count > 0 ? 'text-status-danger font-semibold' : 'text-ink-secondary'}">
														{rt.error_5xx_count}
													</td>
												</tr>
											{/each}
										{/if}
									</tbody>
								</table>
							</div>
						</section>
					{/if}

					<!-- PostgreSQL Table & Index Health -->
					{#if health.postgres?.tables}
						<section class="rounded-xl border border-border bg-surface overflow-hidden">
							<div class="px-5 py-3.5 border-b border-border flex flex-wrap items-center justify-between gap-2">
								<h3 class="text-sm font-semibold text-ink-primary">PostgreSQL Table &amp; Index Health</h3>
								<span class="text-xs font-mono text-ink-secondary">
									DB {health.postgres.database_size_mb.toFixed(1)} MB · Cache Hit {(health.postgres.cache_hit_ratio * 100).toFixed(2)}%{#if health.postgres.stats_reset_at} · Stats reset {new Date(health.postgres.stats_reset_at).toLocaleString()}{/if}
								</span>
							</div>
							{#if health.postgres.tables.some((t) => t.stats_stale)}
								<p class="px-5 py-2 text-[11px] text-status-warn bg-status-warn-bg border-b border-border">
									Cumulative stats were reset — row counts fall back to the catalog estimate (pg_class.reltuples) until
									<code class="font-mono">ANALYZE</code> runs. Dead-tuple ratios may not reflect recent churn.
								</p>
							{/if}
							<div class="overflow-x-auto">
								<table class="w-full text-left text-xs">
									<thead class="bg-subtle text-ink-secondary border-b border-border">
										<tr>
											<th class="px-4 py-2.5 font-medium">Table</th>
											<th
												class="px-4 py-2.5 font-medium text-right"
												title="Live stats row estimate when analyzed; falls back to pg_class.reltuples if stats were reset."
												>Est. Rows</th
											>
											<th class="px-4 py-2.5 font-medium text-right">Seq Scans</th>
											<th class="px-4 py-2.5 font-medium text-right">Idx Scans</th>
											<th class="px-4 py-2.5 font-medium text-right">Seq %</th>
											<th class="px-4 py-2.5 font-medium text-right">Dead %</th>
											<th class="px-4 py-2.5 font-medium">Health</th>
										</tr>
									</thead>
									<tbody class="divide-y divide-border">
										{#if health.postgres.tables.length === 0}
											<tr>
												<td colspan="7" class="px-4 py-6 text-center text-ink-secondary">
													No table statistics available.
												</td>
											</tr>
										{:else}
											{#each health.postgres.tables as tbl (tbl.table_name)}
												<tr>
													<td class="px-4 py-3 font-mono text-[11px] font-medium text-ink-primary">{tbl.table_name}</td>
													<td
														class="px-4 py-3 text-right font-mono text-ink-secondary"
														title={tbl.last_analyze_at
															? `Last analyzed: ${new Date(tbl.last_analyze_at).toLocaleString()}`
															: 'Not analyzed since stats reset'}
													>
														{tbl.live_tuples.toLocaleString()}
													</td>
													<td class="px-4 py-3 text-right font-mono text-ink-secondary">{tbl.seq_scan.toLocaleString()}</td>
													<td class="px-4 py-3 text-right font-mono text-ink-secondary">{tbl.idx_scan.toLocaleString()}</td>
													<td class="px-4 py-3 text-right font-mono text-ink-secondary">{(tbl.seq_scan_ratio * 100).toFixed(1)}%</td>
													<td class="px-4 py-3 text-right font-mono text-ink-secondary">{(tbl.dead_tuple_ratio * 100).toFixed(1)}%</td>
													<td class="px-4 py-3">
														<div class="flex flex-wrap items-center gap-1">
															{#if tbl.warning === 'high_seq_scan'}
																<span class="inline-flex px-2 py-0.5 rounded-full text-[11px] font-semibold bg-status-warn-bg text-status-warn">
																	High Seq Scans
																</span>
															{:else if tbl.warning === 'high_dead_tuples'}
																<span class="inline-flex px-2 py-0.5 rounded-full text-[11px] font-semibold bg-status-warn-bg text-status-warn">
																	High Dead Tuples
																</span>
															{/if}
															{#if tbl.stats_stale}
																<span
																	class="inline-flex px-2 py-0.5 rounded-full text-[11px] font-semibold bg-status-warn-bg text-status-warn"
																	title="Table has no analyze timestamp in pg_stat_user_tables; run ANALYZE to refresh stats."
																>
																	Stats Stale
																</span>
															{:else if !tbl.warning}
																<span class="inline-flex px-2 py-0.5 rounded-full text-[11px] font-semibold bg-status-good-bg text-status-good">
																	OK
																</span>
															{/if}
														</div>
													</td>
												</tr>
											{/each}
										{/if}
									</tbody>
								</table>
							</div>
						</section>
					{/if}
				{/if}
			</div>
		</div>
	{/if}
</div>

<!-- Native Copy Link Modal -->
<dialog
	bind:this={copyDialogEl}
	aria-labelledby="copy-invite-dialog-title"
	onclose={() => {
		createdInvite = null;
		copied = false;
	}}
	class="rounded-2xl border border-border bg-surface text-ink-primary p-6 shadow-2xl w-full max-w-md backdrop:bg-black/50"
>
	<h1 id="copy-invite-dialog-title" class="text-base font-bold text-ink-primary">
		Single-Use Invite Link Created
	</h1>
	<p class="text-xs text-ink-secondary mt-1">
		Copy and share this link now. For security, the raw token cannot be viewed again after closing this dialog.
	</p>

	{#if createdInvite?.email_dispatched}
		<p class="mt-3 rounded-lg bg-status-good-bg text-status-good px-3 py-2 text-xs font-medium">
			An invitation email has also been queued for {createdInvite.recipient_email}.
		</p>
	{/if}

	<div class="mt-4 rounded-lg border border-border bg-subtle p-3">
		<code data-testid="generated-invite-url" class="block text-[11px] break-all text-ink-primary">
			{createdInvite?.invite_url || ''}
		</code>
	</div>

	<div class="mt-5 flex items-center justify-end gap-2">
		<button
			type="button"
			onclick={closeCopyDialog}
			class="rounded-lg border border-border px-3 py-2 text-xs font-medium text-ink-secondary hover:bg-surface-hover"
		>
			Close
		</button>
		<!-- svelte-ignore a11y_autofocus -->
		<button
			type="button"
			autofocus
			onclick={() => void copyInviteURL()}
			data-testid="copy-invite-url-btn"
			class="rounded-lg bg-accent-primary text-accent-primary-text px-4 py-2 text-xs font-semibold hover:opacity-90"
		>
			{copied ? 'Copied!' : 'Copy Link'}
		</button>
	</div>
</dialog>

<!-- Native Delete User Confirmation Modal -->
<dialog
	bind:this={deleteDialogEl}
	aria-labelledby="delete-user-dialog-title"
	onclose={() => {
		userToDelete = null;
		confirmEmailInput = '';
	}}
	class="rounded-2xl border border-status-danger/40 bg-surface text-ink-primary p-6 shadow-2xl w-full max-w-md backdrop:bg-black/50"
>
	<h1 id="delete-user-dialog-title" class="text-base font-bold text-status-danger">
		Permanently Delete User
	</h1>
	<p class="text-xs text-ink-secondary mt-2 leading-relaxed">
		Deleting <strong class="text-ink-primary">{userToDelete?.email}</strong> will remove their Authentik account,
		revoke access, and <strong class="text-ink-primary">permanently cascade-delete any personal workspace they solely own</strong>
		along with all its financial records.
	</p>

	<form onsubmit={confirmDeleteUser} class="mt-4 space-y-4">
		<div>
			<label for="confirm-delete-email" class="block text-xs font-medium text-ink-primary mb-1">
				Type <span class="font-mono">{userToDelete?.email}</span> to confirm
			</label>
			<input
				id="confirm-delete-email"
				type="email"
				spellcheck="false"
				autocomplete="off"
				bind:value={confirmEmailInput}
				data-testid="confirm-delete-email-input"
				class="w-full rounded-lg border border-border bg-subtle px-3 py-2 text-xs text-ink-primary"
			/>
		</div>

		<div class="flex items-center justify-end gap-2">
			<!-- svelte-ignore a11y_autofocus -->
			<button
				type="button"
				autofocus
				onclick={closeDeleteModal}
				class="rounded-lg border border-border px-3 py-2 text-xs font-medium text-ink-secondary hover:bg-surface-hover"
			>
				Cancel
			</button>
			<button
				type="submit"
				disabled={deletingUser || !userToDelete || confirmEmailInput.trim().toLowerCase() !== userToDelete.email.toLowerCase()}
				data-testid="confirm-delete-user-btn"
				class="rounded-lg bg-status-danger text-white px-4 py-2 text-xs font-semibold hover:opacity-90 disabled:opacity-40"
			>
				{deletingUser ? 'Deleting...' : 'Delete User'}
			</button>
		</div>
	</form>
</dialog>

<!-- Native Delete Workspace Confirmation Modal -->
<dialog
	bind:this={deleteWorkspaceDialogEl}
	aria-labelledby="delete-workspace-dialog-title"
	onclose={() => {
		workspaceToDelete = null;
		confirmWorkspaceNameInput = '';
	}}
	class="rounded-2xl border border-status-danger/40 bg-surface text-ink-primary p-6 shadow-2xl w-full max-w-md backdrop:bg-black/50"
>
	<h1 id="delete-workspace-dialog-title" class="text-base font-bold text-status-danger">
		Permanently Delete Workspace
	</h1>
	<p class="text-xs text-ink-secondary mt-2 leading-relaxed">
		Deleting <strong class="text-ink-primary">{workspaceToDelete?.workspace_name}</strong>
		{#if workspaceToDelete?.owner_email}
			(owned by <span class="font-mono text-ink-primary">{workspaceToDelete.owner_email}</span>)
		{/if}
		will <strong class="text-ink-primary">permanently cascade-delete all accounts, transactions, budgets,
		receipts, and SimpleFIN connections</strong> in this workspace for all {workspaceToDelete?.member_count ?? 0}
		member(s). This action cannot be undone.
	</p>

	<form onsubmit={confirmDeleteWorkspace} class="mt-4 space-y-4">
		<div>
			<label for="confirm-delete-workspace-name" class="block text-xs font-medium text-ink-primary mb-1">
				Type <span class="font-mono">{workspaceToDelete?.workspace_name}</span> to confirm
			</label>
			<input
				id="confirm-delete-workspace-name"
				type="text"
				spellcheck="false"
				autocomplete="off"
				bind:value={confirmWorkspaceNameInput}
				data-testid="confirm-delete-workspace-name-input"
				class="w-full rounded-lg border border-border bg-subtle px-3 py-2 text-xs text-ink-primary"
			/>
		</div>

		<div class="flex items-center justify-end gap-2">
			<!-- svelte-ignore a11y_autofocus -->
			<button
				type="button"
				autofocus
				onclick={closeDeleteWorkspaceModal}
				class="rounded-lg border border-border px-3 py-2 text-xs font-medium text-ink-secondary hover:bg-surface-hover"
			>
				Cancel
			</button>
			<button
				type="submit"
				disabled={deletingWorkspace || !workspaceToDelete || confirmWorkspaceNameInput.trim() !== workspaceToDelete.workspace_name}
				data-testid="confirm-delete-workspace-btn"
				class="rounded-lg bg-status-danger text-white px-4 py-2 text-xs font-semibold hover:opacity-90 disabled:opacity-40"
			>
				{deletingWorkspace ? 'Deleting...' : 'Delete Workspace'}
			</button>
		</div>
	</form>
</dialog>

<!-- Native Revoke Plaid Item Confirmation Modal -->
<dialog
	bind:this={revokePlaidDialogEl}
	aria-labelledby="revoke-plaid-dialog-title"
	onclose={() => {
		plaidItemToRevoke = null;
	}}
	class="rounded-2xl border border-status-danger/40 bg-surface text-ink-primary p-6 shadow-2xl w-full max-w-md backdrop:bg-black/50"
>
	<h1 id="revoke-plaid-dialog-title" class="text-base font-bold text-status-danger">
		Revoke Plaid Connection
	</h1>
	<p class="text-xs text-ink-secondary mt-2 leading-relaxed">
		Revoking <strong class="text-ink-primary">{plaidItemToRevoke?.institution_name}</strong> calls Plaid
		<code class="font-mono">/item/remove</code> and disconnects live syncing while keeping existing budget
		accounts and transactions intact.
		<strong class="text-ink-primary">Plaid Trial slots are not refunded when an Item is removed.</strong>
	</p>
	<div class="mt-5 flex items-center justify-end gap-2">
		<button
			type="button"
			onclick={closeRevokePlaidModal}
			class="rounded-lg border border-border px-3 py-2 text-xs font-medium text-ink-secondary hover:bg-surface-hover"
		>
			Cancel
		</button>
		<button
			type="button"
			disabled={revokingPlaidItem}
			onclick={() => void confirmRevokePlaidItem()}
			data-testid="confirm-revoke-plaid-btn"
			class="rounded-lg bg-status-danger text-white px-4 py-2 text-xs font-semibold hover:opacity-90 disabled:opacity-40"
		>
			{revokingPlaidItem ? 'Revoking...' : 'Revoke Connection'}
		</button>
	</div>
</dialog>

<!-- Native Disconnect Stripe Account Confirmation Modal -->
<dialog
	bind:this={disconnectStripeDialogEl}
	aria-labelledby="disconnect-stripe-dialog-title"
	onclose={() => {
		stripeAccountToDisconnect = null;
	}}
	class="rounded-2xl border border-status-danger/40 bg-surface text-ink-primary p-6 shadow-2xl w-full max-w-md backdrop:bg-black/50"
>
	<h1 id="disconnect-stripe-dialog-title" class="text-base font-bold text-status-danger">
		Disconnect Stripe Account
	</h1>
	<p class="text-xs text-ink-secondary mt-2 leading-relaxed">
		Disconnecting <strong class="text-ink-primary">{stripeAccountToDisconnect?.institution_name} · {stripeAccountToDisconnect?.display_name}</strong>
		calls Stripe Disconnect/Unsubscribe to stop recurring billing while keeping existing budget accounts and transactions intact.
	</p>
	<div class="mt-5 flex items-center justify-end gap-2">
		<button
			type="button"
			onclick={closeDisconnectStripeModal}
			class="rounded-lg border border-border px-3 py-2 text-xs font-medium text-ink-secondary hover:bg-surface-hover"
		>
			Cancel
		</button>
		<button
			type="button"
			disabled={disconnectingStripeAccount}
			onclick={() => void confirmDisconnectStripeAccount()}
			data-testid="confirm-disconnect-stripe-btn"
			class="rounded-lg bg-status-danger text-white px-4 py-2 text-xs font-semibold hover:opacity-90 disabled:opacity-40"
		>
			{disconnectingStripeAccount ? 'Disconnecting...' : 'Disconnect Account'}
		</button>
	</div>
</dialog>

<style>
	dialog:modal {
		overscroll-behavior: contain;
	}
	dialog::backdrop {
		overflow: hidden;
		overscroll-behavior: contain;
	}
	.admin-tab[aria-selected='true']::after {
		content: '';
		position: absolute;
		inset: auto 0.5rem 0;
		border-block-end: 2px solid currentColor;
	}
</style>

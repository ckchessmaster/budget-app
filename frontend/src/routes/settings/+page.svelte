<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { deleteFutureMonthBudgets } from '$lib/api/budget';
	import { fetchPlaidStatus, type PlaidStatusResponse } from '$lib/api/plaid';
	import { fetchPrivacyStatus } from '$lib/api/privacy';
	import {
		dismissReceiptVerification,
		fetchReceiptSettings,
		type ReceiptSettingsDTO
	} from '$lib/api/receipts';
	import {
		disconnectSimpleFIN,
		fetchSimpleFINDiagnostics,
		runSimpleFINProbe,
		type SimpleFINDiagnostics,
		type SimpleFINProbeMode,
		type SimpleFINProbeResult
	} from '$lib/api/simplefin';
	import { fetchAccounts } from '$lib/api/transactions';
	import { getAppVersion } from '$lib/config';
	import SimpleFINSetupModal from '$lib/components/accounts/SimpleFINSetupModal.svelte';
	import SimulatorWorkbench from '$lib/components/demo/SimulatorWorkbench.svelte';
	import PushPromptModal from '$lib/components/notifications/PushPromptModal.svelte';
	import { generateGmailFilterXml } from '$lib/components/receipts/GmailXmlGenerator';
	import HouseholdSection from '$lib/components/settings/HouseholdSection.svelte';
	import {
		detectPushEnvironment,
		fetchPushConfig,
		getExistingPushSubscription,
		unsubscribeFromPushNotifications,
		type PushEnvironment,
		type PushServerConfig
	} from '$lib/notifications/push';
	import { auth } from '$lib/stores/auth.svelte';
	import { demo } from '$lib/stores/demo.svelte';
	import { navBadges } from '$lib/stores/navBadges.svelte';
	import { pwaInstall } from '$lib/stores/pwaInstall.svelte';
	import { theme } from '$lib/stores/theme.svelte';
	import { tips } from '$lib/stores/tips.svelte';
	import { workspace } from '$lib/stores/workspace.svelte';

	let workspaceNameInput = $state('');
	let savingWorkspace = $state(false);
	let workspaceFeedback = $state<string | null>(null);
	let workspaceError = $state<string | null>(null);

	let togglingDemo = $state(false);
	let resettingDemo = $state(false);
	let confirmResetDemo = $state(false);
	let tipsFeedback = $state('');
	let demoError = $state<string | null>(null);

	let simplefinModalOpen = $state(false);
	let linkedSimpleFINIds = $state<string[]>([]);
	let existingAccounts = $state<import('$lib/types/transaction').AccountItem[]>([]);
	let plaidStatus = $state<PlaidStatusResponse | null>(null);
	let privacyStatus = $state<import('$lib/types/privacy').PrivacyStatusResponse | null>(null);
	let confirmDisconnect = $state(false);
	let disconnecting = $state(false);
	let bankError = $state<string | null>(null);
	let feedDiagnostics = $state<SimpleFINDiagnostics | null>(null);
	let diagnosticsOpen = $state(false);
	let diagnosticsLoading = $state(false);
	let diagnosticsError = $state<string | null>(null);

	let probeMode = $state<SimpleFINProbeMode>('balances_only');
	let probeLookbackDays = $state(30);
	let probeLoading = $state(false);
	let probeError = $state<string | null>(null);
	let probeResult = $state<SimpleFINProbeResult | null>(null);
	let probeRawOpen = $state(false);
	let probeRawCopied = $state(false);

	async function loadFeedDiagnostics() {
		diagnosticsLoading = true;
		diagnosticsError = null;
		try {
			feedDiagnostics = await fetchSimpleFINDiagnostics();
		} catch (err) {
			diagnosticsError = err instanceof Error ? err.message : 'Failed to load feed diagnostics';
		} finally {
			diagnosticsLoading = false;
		}
	}

	function toggleDiagnostics() {
		diagnosticsOpen = !diagnosticsOpen;
		if (diagnosticsOpen && !feedDiagnostics && !diagnosticsLoading) {
			void loadFeedDiagnostics();
		}
	}

	async function handleRunLiveProbe() {
		probeLoading = true;
		probeError = null;
		probeRawCopied = false;
		try {
			probeResult = await runSimpleFINProbe(
				probeMode === 'full'
					? { mode: 'full', lookback_days: probeLookbackDays }
					: { mode: 'balances_only' }
			);
		} catch (err) {
			probeError = err instanceof Error ? err.message : 'Failed to run live bridge probe';
		} finally {
			probeLoading = false;
		}
	}

	function formatProbeRawJson(raw: string): string {
		try {
			return JSON.stringify(JSON.parse(raw), null, 2);
		} catch {
			return raw;
		}
	}

	async function handleCopyProbeRaw() {
		if (!probeResult?.raw_json) return;
		try {
			await navigator.clipboard.writeText(formatProbeRawJson(probeResult.raw_json));
			probeRawCopied = true;
			setTimeout(() => {
				probeRawCopied = false;
			}, 2000);
		} catch {
			probeError = 'Could not copy raw response to clipboard';
		}
	}
	const appVersion = getAppVersion();

	let copiedAlias = $state(false);
	let receiptSettings = $state<ReceiptSettingsDTO | null>(null);
	let receiptLoading = $state(false);
	let receiptError = $state<string | null>(null);
	let copiedVerificationCode = $state(false);
	let copiedVerificationLink = $state(false);
	let dismissingVerification = $state(false);
	let waitingForVerification = $state(false);

	let activeReceiptAlias = $derived(
		receiptSettings?.inbound_email_alias || demo.inboundReceiptAlias || ''
	);
	let safeVerificationLink = $derived.by(() => {
		const raw = receiptSettings?.latest_verification_link?.trim();
		if (!raw) return null;
		try {
			const parsed = new URL(raw);
			const host = parsed.hostname.toLowerCase();
			if (
				parsed.protocol === 'https:' &&
				(host === 'mail-settings.google.com' ||
					host === 'mail.google.com' ||
					host.endsWith('.mail.google.com') ||
					host.endsWith('.mail-settings.google.com'))
			) {
				return parsed.toString();
			}
		} catch {
			return null;
		}
		return null;
	});

	let deletingFutureBudgets = $state(false);
	let confirmDeleteFutureBudgets = $state(false);
	let futureBudgetsFeedback = $state<string | null>(null);
	let futureBudgetsError = $state<string | null>(null);

	async function handleDeleteFutureBudgets() {
		deletingFutureBudgets = true;
		futureBudgetsError = null;
		futureBudgetsFeedback = null;
		try {
			const data = await deleteFutureMonthBudgets();
			confirmDeleteFutureBudgets = false;
			const count = data.deleted_count ?? 0;
			if (count === 0) {
				futureBudgetsFeedback = 'No future month budgets found to delete.';
			} else if (typeof data.deleted_months === 'number') {
				futureBudgetsFeedback = `Deleted ${data.deleted_months} future month(s) (${count} category/budget record(s)).`;
			} else {
				futureBudgetsFeedback = `Deleted ${count} future month budget record(s).`;
			}
		} catch (err) {
			futureBudgetsError = err instanceof Error ? err.message : 'Failed to delete future month budgets.';
		} finally {
			deletingFutureBudgets = false;
		}
	}

	let pushLoading = $state(true);
	let pushConfig = $state<PushServerConfig | null>(null);
	let pushEnv = $state<PushEnvironment>(detectPushEnvironment());
	let pushSubscribed = $state(false);
	let pushModalOpen = $state(false);
	let disablingPush = $state(false);
	let pushError = $state<string | null>(null);

	let themeMode = $derived<'light' | 'dark' | 'system'>(theme.override ?? 'system');
	let isSyncing = $derived(demo.syncStatus === 'running' || demo.syncStatus === 'retrying');

	async function refreshPushState() {
		pushLoading = true;
		pushError = null;
		pushEnv = detectPushEnvironment();
		try {
			const [cfg, existingSub] = await Promise.all([
				fetchPushConfig().catch(() => null),
				getExistingPushSubscription().catch(() => null)
			]);
			pushConfig = cfg;
			pushSubscribed = Boolean(existingSub);
		} finally {
			pushLoading = false;
		}
	}

	async function handleDisablePush() {
		disablingPush = true;
		pushError = null;
		try {
			await unsubscribeFromPushNotifications();
			pushSubscribed = false;
		} catch (err) {
			pushError = err instanceof Error ? err.message : 'Failed to disable push alerts';
		} finally {
			disablingPush = false;
		}
	}

	$effect(() => {
		if (demo.loaded) {
			workspaceNameInput = demo.workspaceName;
		}
	});

	async function refreshReceiptSettings() {
		receiptLoading = true;
		receiptError = null;
		try {
			const res = await fetchReceiptSettings();
			receiptSettings = res;
			if (res.latest_verification_code || res.latest_verification_link) {
				waitingForVerification = false;
			}
		} catch (err) {
			receiptError = err instanceof Error ? err.message : 'Failed to load receipt settings';
		} finally {
			receiptLoading = false;
		}
	}

	async function refreshLinkedAccounts() {
		const [accts, pStatus, privStatus] = await Promise.all([
			fetchAccounts().catch(() => []),
			fetchPlaidStatus().catch(() => null),
			fetchPrivacyStatus().catch(() => null),
			refreshReceiptSettings().catch(() => {})
		]);
		existingAccounts = accts;
		linkedSimpleFINIds = accts
			.map((a) => a.externalAccountId)
			.filter((id): id is string => Boolean(id));
		plaidStatus = pStatus;
		privacyStatus = privStatus;
	}

	$effect(() => {
		if (!waitingForVerification || !auth.isAuthenticated) return;
		const timer = setInterval(() => {
			void refreshReceiptSettings();
		}, 10000);
		return () => clearInterval(timer);
	});

	onMount(async () => {
		await auth.ready();
		if (!auth.isAuthenticated && !auth.canAccessOffline) {
			void goto('/login');
			return;
		}
		await Promise.all([
			workspace.load().catch(() => {}),
			demo.load().catch((err) => {
				demoError = err instanceof Error ? err.message : 'Failed to load settings';
			}),
			refreshLinkedAccounts()
		]);
		void refreshPushState();
	});

	let lastSettingsKey = $state('');
	$effect(() => {
		const key = `${workspace.activeWorkspaceId}:${demo.dataVersion}`;
		if (key !== lastSettingsKey && auth.isAuthenticated) {
			lastSettingsKey = key;
			void refreshLinkedAccounts();
		}
	});

	async function handleToggleDemo(e: Event) {
		const target = e.currentTarget as HTMLInputElement;
		const nextEnabled = target.checked;
		togglingDemo = true;
		demoError = null;
		confirmResetDemo = false;
		try {
			await demo.toggleDemo(nextEnabled);
		} catch (err) {
			demoError = err instanceof Error ? err.message : 'Failed to toggle demo mode';
			target.checked = demo.isDemo;
		} finally {
			togglingDemo = false;
		}
	}

	async function handleResetDemo() {
		resettingDemo = true;
		demoError = null;
		try {
			await demo.resetDemo();
			confirmResetDemo = false;
		} catch (err) {
			demoError = err instanceof Error ? err.message : 'Failed to reset demo data';
		} finally {
			resettingDemo = false;
		}
	}

	async function handleSaveWorkspace(e: SubmitEvent) {
		e.preventDefault();
		if (!workspaceNameInput.trim()) return;
		savingWorkspace = true;
		workspaceError = null;
		workspaceFeedback = null;
		try {
			const trimmed = workspaceNameInput.trim();
			await demo.updateWorkspaceName(trimmed);
			workspace.updateWorkspaceNameLocally(demo.workspaceId, trimmed);
			workspaceFeedback = 'Workspace name updated.';
		} catch (err) {
			workspaceError = err instanceof Error ? err.message : 'Failed to update workspace';
		} finally {
			savingWorkspace = false;
		}
	}

	async function handleDisconnect() {
		disconnecting = true;
		bankError = null;
		try {
			await disconnectSimpleFIN(false);
			confirmDisconnect = false;
			await demo.load();
		} catch (err) {
			bankError = err instanceof Error ? err.message : 'Failed to disconnect SimpleFIN';
		} finally {
			disconnecting = false;
		}
	}

	async function handleCopyAlias() {
		if (!activeReceiptAlias || typeof navigator === 'undefined' || !navigator.clipboard) {
			return;
		}
		await navigator.clipboard.writeText(activeReceiptAlias);
		copiedAlias = true;
		setTimeout(() => {
			copiedAlias = false;
		}, 2000);
	}

	async function handleCopyVerificationCode() {
		const code = receiptSettings?.latest_verification_code;
		if (!code || typeof navigator === 'undefined' || !navigator.clipboard) {
			return;
		}
		await navigator.clipboard.writeText(code);
		copiedVerificationCode = true;
		setTimeout(() => {
			copiedVerificationCode = false;
		}, 2000);
	}

	async function handleCopyVerificationLink() {
		if (!safeVerificationLink || typeof navigator === 'undefined' || !navigator.clipboard) {
			return;
		}
		await navigator.clipboard.writeText(safeVerificationLink);
		copiedVerificationLink = true;
		setTimeout(() => {
			copiedVerificationLink = false;
		}, 2000);
	}

	async function handleDismissVerification() {
		dismissingVerification = true;
		receiptError = null;
		try {
			await dismissReceiptVerification();
			if (receiptSettings) {
				receiptSettings = {
					...receiptSettings,
					latest_verification_code: null,
					latest_verification_link: null,
					verification_received_at: null
				};
			}
		} catch (err) {
			receiptError = err instanceof Error ? err.message : 'Failed to dismiss verification code';
		} finally {
			dismissingVerification = false;
		}
	}

	function handleDownloadGmailFilter() {
		if (!activeReceiptAlias || typeof document === 'undefined') return;
		const xml = generateGmailFilterXml(activeReceiptAlias);
		const blob = new Blob([xml], { type: 'application/xml;charset=utf-8' });
		const url = URL.createObjectURL(blob);
		const a = document.createElement('a');
		a.href = url;
		a.download = 'kingdon-finance-gmail-receipt-filter.xml';
		document.body.appendChild(a);
		a.click();
		a.remove();
		URL.revokeObjectURL(url);
	}

	function formatTimestamp(iso: string | null): string {
		if (!iso) return 'Never';
		const d = new Date(iso);
		if (Number.isNaN(d.getTime())) return iso;
		return d.toLocaleString();
	}
</script>

<div class="max-w-5xl mx-auto p-4 sm:p-6 space-y-6">
	<div class="flex flex-wrap items-center justify-between gap-4">
		<div>
			<h2 class="text-xl sm:text-2xl font-bold text-slate-900 dark:text-white">Settings</h2>
			<p class="text-[13px] text-slate-500 dark:text-slate-400">
				Demo Sandbox &amp; Fake SimpleFIN Simulator, Bank Connection, Workspace, and Appearance
			</p>
		</div>
	</div>

	<div class="grid grid-cols-1 lg:grid-cols-[200px_minmax(0,1fr)] gap-6 items-start">
		<!-- Section Navigation -->
		<nav
			aria-label="Settings sections"
			class="flex lg:flex-col gap-1 overflow-x-auto lg:sticky lg:top-6 pb-1 lg:pb-0"
		>
			<a
				href="#demo"
				class="px-3 py-2 rounded-lg text-xs font-semibold text-slate-700 dark:text-slate-200 hover:bg-white dark:hover:bg-slate-900 border border-transparent hover:border-slate-200 dark:hover:border-slate-800 whitespace-nowrap"
			>
				Demo Mode &amp; Simulator
			</a>
			<a
				href="#bank"
				class="px-3 py-2 rounded-lg text-xs font-semibold text-slate-700 dark:text-slate-200 hover:bg-white dark:hover:bg-slate-900 border border-transparent hover:border-slate-200 dark:hover:border-slate-800 whitespace-nowrap"
			>
				Bank Connection
			</a>
			<a
				href="#workspace"
				class="px-3 py-2 rounded-lg text-xs font-semibold text-slate-700 dark:text-slate-200 hover:bg-white dark:hover:bg-slate-900 border border-transparent hover:border-slate-200 dark:hover:border-slate-800 whitespace-nowrap"
			>
				Workspace
			</a>
			<a
				href="#household"
				class="px-3 py-2 rounded-lg text-xs font-semibold text-slate-700 dark:text-slate-200 hover:bg-white dark:hover:bg-slate-900 border border-transparent hover:border-slate-200 dark:hover:border-slate-800 whitespace-nowrap"
			>
				Household
			</a>
			<a
				href="#receipts"
				class="px-3 py-2 rounded-lg text-xs font-semibold text-slate-700 dark:text-slate-200 hover:bg-white dark:hover:bg-slate-900 border border-transparent hover:border-slate-200 dark:hover:border-slate-800 whitespace-nowrap"
			>
				Receipt Forwarding
			</a>
			<a
				href="#appearance"
				class="px-3 py-2 rounded-lg text-xs font-semibold text-slate-700 dark:text-slate-200 hover:bg-white dark:hover:bg-slate-900 border border-transparent hover:border-slate-200 dark:hover:border-slate-800 whitespace-nowrap"
			>
				Appearance
			</a>
			<a
				href="#notifications"
				class="px-3 py-2 rounded-lg text-xs font-semibold text-slate-700 dark:text-slate-200 hover:bg-white dark:hover:bg-slate-900 border border-transparent hover:border-slate-200 dark:hover:border-slate-800 whitespace-nowrap"
			>
				Push Notifications
			</a>
		</nav>

		<!-- Sections -->
		<div class="space-y-6 min-w-0">
			<!-- Section 1: Demo Mode & Fake SimpleFIN Simulator -->
			<section
				id="demo"
				data-tip-anchor="settings-demo"
				class="rounded-2xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-5 space-y-5 shadow-xs"
			>
				<div class="flex flex-wrap items-start justify-between gap-4">
					<div class="space-y-1 max-w-xl">
						<div class="flex items-center gap-2">
							<h3 class="text-base font-bold text-slate-900 dark:text-white">
								Demo Mode &amp; SimpleFIN Sandbox
							</h3>
							{#if demo.isDemo}
								<span class="px-2 py-0.5 rounded-full text-[10px] font-bold uppercase tracking-wide bg-amber-100 text-amber-800 dark:bg-amber-500/20 dark:text-amber-300">
									Active
								</span>
							{/if}
						</div>
						<p class="text-xs text-slate-500 dark:text-slate-400">
							Switch into a completely isolated demo workspace with a built-in fake SimpleFIN Bridge. Simulate pending authorizations, tip deltas, transfers, manual deduplication, and bank errors through the real Temporal pipeline without touching your real budget.
						</p>
					</div>

					<label class="inline-flex items-center gap-2.5 cursor-pointer select-none shrink-0">
						<span class="text-xs font-semibold text-slate-700 dark:text-slate-200">
							{demo.isDemo ? 'Demo Mode On' : 'Demo Mode Off'}
						</span>
						<input
							type="checkbox"
							{...({ switch: '' } as Record<string, unknown>)}
							checked={demo.isDemo}
							disabled={togglingDemo || resettingDemo}
							onchange={handleToggleDemo}
							data-testid="demo-mode-toggle"
							class="demo-switch bg-slate-300 dark:bg-slate-700 checked:bg-emerald-600"
						/>
					</label>
				</div>

				{#if demoError}
					<div class="rounded-lg border border-rose-200 dark:border-rose-500/30 bg-rose-50 dark:bg-rose-500/10 px-3 py-2 text-xs text-rose-700 dark:text-rose-300">
						{demoError}
					</div>
				{/if}

				{#if demo.isDemo}
					<div class="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-amber-200 dark:border-amber-500/30 bg-amber-50/70 dark:bg-amber-500/10 px-4 py-3">
						<p class="text-xs text-amber-900 dark:text-amber-200">
							Toggling Demo Mode off preserves this sandbox for next time and returns you to your personal workspace.
						</p>

						<div class="flex items-center gap-2 shrink-0">
							{#if confirmResetDemo}
								<button
									type="button"
									disabled={resettingDemo}
									onclick={handleResetDemo}
									data-testid="confirm-reset-demo-btn"
									class="px-3 py-1.5 rounded-lg text-xs font-semibold bg-rose-600 hover:bg-rose-500 text-white"
								>
									{resettingDemo ? 'Resetting...' : 'Confirm Wipe & Re-seed'}
								</button>
								<button
									type="button"
									onclick={() => (confirmResetDemo = false)}
									class="px-3 py-1.5 rounded-lg text-xs text-slate-700 dark:text-slate-300 hover:bg-white/60 dark:hover:bg-slate-800"
								>
									Cancel
								</button>
							{:else}
								<button
									type="button"
									onclick={() => (confirmResetDemo = true)}
									data-testid="reset-demo-btn"
									class="px-3 py-1.5 rounded-lg text-xs font-semibold border border-rose-300 dark:border-rose-500/40 bg-white dark:bg-slate-900 text-rose-700 dark:text-rose-300 hover:bg-rose-50 dark:hover:bg-rose-500/15"
								>
									Reset Demo Data
								</button>
							{/if}
						</div>
					</div>

					<SimulatorWorkbench />
				{/if}
			</section>

			<!-- Section 2: Bank Connection (SimpleFIN) -->
			<section
				id="bank"
				class="rounded-2xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-5 space-y-4 shadow-xs"
			>
				<div class="flex flex-wrap items-start justify-between gap-3">
					<div>
						<h3 class="text-base font-bold text-slate-900 dark:text-white">
							Bank Connection (SimpleFIN)
						</h3>
						<p class="text-xs text-slate-500 dark:text-slate-400">
							Encrypted SimpleFIN Bridge connection for the active workspace
						</p>
					</div>

					<span
						class="px-2.5 py-1 rounded-full text-[11px] font-semibold {demo.simplefin.connected
							? demo.simplefin.is_demo_bridge
								? 'bg-sky-100 text-sky-800 dark:bg-sky-500/20 dark:text-sky-300'
								: 'bg-emerald-100 text-emerald-800 dark:bg-emerald-500/20 dark:text-emerald-300'
							: 'bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-400'}"
					>
						{#if demo.simplefin.connected}
							{demo.simplefin.is_demo_bridge
								? 'Connected — Fake SimpleFIN Demo Bridge'
								: 'Connected — SimpleFIN Bridge'}
						{:else}
							Not Connected
						{/if}
					</span>
				</div>

				<div class="text-xs text-slate-600 dark:text-slate-300">
					<span class="text-slate-500 dark:text-slate-400">Last synced:</span>
					<span class="font-medium ml-1">{formatTimestamp(demo.simplefin.last_synced_at)}</span>
				</div>

				<div class="pt-1">
					<button
						type="button"
						onclick={toggleDiagnostics}
						data-testid="feed-diagnostics-toggle"
						class="px-3 py-1.5 rounded-lg text-xs font-semibold border border-slate-200 dark:border-slate-700 text-slate-600 dark:text-slate-300 hover:bg-slate-50 dark:hover:bg-slate-800"
					>
						{diagnosticsOpen ? 'Hide feed diagnostics' : 'Check feed health'}
					</button>
				</div>

				{#if diagnosticsOpen}
					<div data-testid="feed-diagnostics-panel" class="rounded-lg border border-slate-200 dark:border-slate-700 p-3 space-y-2 text-xs">
						{#if diagnosticsLoading}
							<p class="text-slate-500 dark:text-slate-400">Loading feed diagnostics…</p>
						{:else if diagnosticsError}
							<p class="text-rose-700 dark:text-rose-300">{diagnosticsError}</p>
						{:else if feedDiagnostics}
							{#if feedDiagnostics.feed.no_new_transactions_in_30_days}
								<div data-testid="feed-diagnostics-stale" class="rounded-lg border border-amber-200 dark:border-amber-500/30 bg-amber-50 dark:bg-amber-500/10 p-2.5 text-amber-800 dark:text-amber-200">
									<p class="font-semibold">Feed looks stale</p>
									<p class="mt-0.5">
										Sync jobs are running, but no linked account has received a new transaction
										in the last 30 days. If your bank apps show newer activity, the SimpleFIN
										bridge is likely serving old data — re-authenticate your bank connections at
										SimpleFIN Bridge, then reconnect here.
									</p>
								</div>
							{/if}
							<div class="grid grid-cols-2 gap-x-4 gap-y-1 text-slate-600 dark:text-slate-300 sm:grid-cols-4">
								<p><span class="text-slate-400">Linked accounts:</span> <span class="font-medium">{feedDiagnostics.feed.linked_accounts}</span></p>
								<p><span class="text-slate-400">Newest tx:</span> <span class="font-medium">{feedDiagnostics.feed.newest_transaction_date?.slice(0, 10) ?? 'never'}</span></p>
								<p><span class="text-slate-400">Last 7 days:</span> <span class="font-medium">{feedDiagnostics.feed.transactions_last_7_days}</span></p>
								<p><span class="text-slate-400">Pending:</span> <span class="font-medium">{feedDiagnostics.feed.pending_transactions}</span></p>
							</div>
							{#if feedDiagnostics.accounts.length > 0}
								<table class="w-full text-left">
									<thead>
										<tr class="text-[11px] text-slate-400 border-b border-slate-100 dark:border-slate-800">
											<th class="py-1 font-medium">Account</th>
											<th class="py-1 font-medium">Newest tx</th>
											<th class="py-1 font-medium">Last 30d</th>
											<th class="py-1 font-medium text-right">Balance</th>
										</tr>
									</thead>
									<tbody>
										{#each feedDiagnostics.accounts as acct (acct.id)}
											<tr class="border-b border-slate-50 dark:border-slate-800/50 last:border-0">
												<td class="py-1 pr-2 text-slate-700 dark:text-slate-200">{acct.name}</td>
												<td class="py-1 pr-2 {acct.latest_transaction_date ? 'text-slate-600 dark:text-slate-300' : 'text-amber-600 dark:text-amber-400'}">
													{acct.latest_transaction_date?.slice(0, 10) ?? 'never'}
												</td>
												<td class="py-1 pr-2 {acct.transactions_last_30_days === 0 ? 'text-amber-600 dark:text-amber-400' : 'text-slate-600 dark:text-slate-300'}">
													{acct.transactions_last_30_days}
												</td>
												<td class="py-1 text-right text-slate-600 dark:text-slate-300">{acct.current_balance}</td>
											</tr>
										{/each}
									</tbody>
								</table>
							{:else}
								<p class="text-slate-500 dark:text-slate-400">
									No bank-linked accounts yet. Connect SimpleFIN to see feed freshness per account.
								</p>
							{/if}

							{#if demo.simplefin.connected && workspace.isOwner}
								<div
									data-testid="live-bridge-probe-section"
									class="pt-3 mt-2 border-t border-slate-200 dark:border-slate-700 space-y-3"
								>
									<div class="flex flex-wrap items-start justify-between gap-2">
										<div>
											<p class="font-semibold text-slate-800 dark:text-slate-100">
												Live Bridge Probe (Read-Only)
											</p>
											<p class="text-[11px] text-slate-500 dark:text-slate-400">
												Queries SimpleFIN Bridge directly via the worker without modifying your ledger.
												Counts toward SimpleFIN's ~24 requests/day quota.
											</p>
										</div>
									</div>

									<div class="flex flex-wrap items-center gap-2">
										<div
											class="inline-flex rounded-lg border border-slate-200 dark:border-slate-700 p-0.5 bg-slate-50 dark:bg-slate-800/70"
											role="group"
											aria-label="Probe mode"
										>
											<button
												type="button"
												onclick={() => (probeMode = 'balances_only')}
												data-testid="probe-mode-balances"
												class="px-2.5 py-1 rounded-md text-[11px] font-semibold transition-colors {probeMode === 'balances_only'
													? 'bg-white dark:bg-slate-900 text-slate-900 dark:text-white shadow-2xs'
													: 'text-slate-600 dark:text-slate-300'}"
											>
												Balances only
											</button>
											<button
												type="button"
												onclick={() => (probeMode = 'full')}
												data-testid="probe-mode-full"
												class="px-2.5 py-1 rounded-md text-[11px] font-semibold transition-colors {probeMode === 'full'
													? 'bg-white dark:bg-slate-900 text-slate-900 dark:text-white shadow-2xs'
													: 'text-slate-600 dark:text-slate-300'}"
											>
												Full fetch
											</button>
										</div>

										{#if probeMode === 'full'}
											<label class="inline-flex items-center gap-1.5 text-[11px] text-slate-600 dark:text-slate-300">
												<span>Lookback:</span>
												<select
													bind:value={probeLookbackDays}
													data-testid="probe-lookback-select"
													class="rounded-md border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900 px-2 py-1 text-[11px] text-slate-800 dark:text-slate-100"
												>
													<option value={7}>7 days</option>
													<option value={30}>30 days</option>
													<option value={60}>60 days</option>
												</select>
											</label>
										{/if}

										<button
											type="button"
											disabled={probeLoading}
											onclick={handleRunLiveProbe}
											data-testid="run-live-probe-btn"
											class="px-3 py-1.5 rounded-lg text-[11px] font-semibold bg-emerald-600 hover:bg-emerald-500 disabled:opacity-50 text-white"
										>
											{probeLoading ? 'Probing bridge…' : 'Run live probe'}
										</button>
									</div>

									{#if probeError}
										<div
											data-testid="live-probe-error"
											class="rounded-lg border border-rose-200 dark:border-rose-500/30 bg-rose-50 dark:bg-rose-500/10 p-2.5 text-rose-700 dark:text-rose-300"
										>
											{probeError}
										</div>
									{/if}

									{#if probeResult}
										<div data-testid="live-probe-result" class="space-y-2.5">
											<div class="flex flex-wrap items-center gap-2 text-[11px]">
												<span
													class="px-2 py-0.5 rounded-full font-semibold {probeResult.http_status >= 200 && probeResult.http_status < 300
														? 'bg-emerald-100 text-emerald-800 dark:bg-emerald-500/20 dark:text-emerald-300'
														: probeResult.http_status === 429
															? 'bg-amber-100 text-amber-800 dark:bg-amber-500/20 dark:text-amber-300'
															: 'bg-rose-100 text-rose-800 dark:bg-rose-500/20 dark:text-rose-300'}"
												>
													HTTP {probeResult.http_status}
												</span>
												<span class="text-slate-500 dark:text-slate-400">
													{probeResult.latency_ms} ms
												</span>
												{#if probeResult.retry_after_seconds}
													<span class="text-amber-700 dark:text-amber-300 font-medium">
														Retry-After: {probeResult.retry_after_seconds}s
													</span>
												{/if}
												<span class="text-slate-400 dark:text-slate-500 truncate max-w-full font-mono" title={probeResult.request_url}>
													{probeResult.request_url}
												</span>
											</div>

											{#if probeResult.decode_error}
												<div class="rounded-lg border border-rose-200 dark:border-rose-500/30 bg-rose-50 dark:bg-rose-500/10 p-2 text-rose-700 dark:text-rose-300">
													Bridge returned invalid JSON: {probeResult.decode_error}
												</div>
											{/if}

											{#if probeResult.bridge_errors.length > 0}
												<div
													data-testid="live-probe-bridge-errors"
													class="rounded-lg border border-amber-200 dark:border-amber-500/30 bg-amber-50 dark:bg-amber-500/10 p-2 text-amber-800 dark:text-amber-200"
												>
													<p class="font-semibold">Bridge reported errors/warnings:</p>
													<ul class="list-disc list-inside mt-0.5 space-y-0.5">
														{#each probeResult.bridge_errors as bErr, i (i)}
															<li>{bErr}</li>
														{/each}
													</ul>
												</div>
											{/if}

											{#if probeResult.accounts.length > 0}
												<div class="overflow-x-auto">
													<table class="w-full text-left border-collapse">
														<thead>
															<tr class="text-[11px] text-slate-400 border-b border-slate-100 dark:border-slate-800">
																<th class="py-1 pr-2 font-medium">Account</th>
																<th class="py-1 pr-2 font-medium text-right">Bridge Bal</th>
																<th class="py-1 pr-2 font-medium text-right">App Bal</th>
																<th class="py-1 pr-2 font-medium">Bridge Bal Date</th>
																{#if probeResult.mode === 'full'}
																	<th class="py-1 pr-2 font-medium">Bridge Newest Tx</th>
																	<th class="py-1 pr-2 font-medium">App Newest Tx</th>
																	<th class="py-1 pr-2 font-medium text-right">Bridge / App Txs</th>
																{/if}
																<th class="py-1 font-medium">Status</th>
															</tr>
														</thead>
														<tbody>
															{#each probeResult.accounts as row (row.external_account_id)}
																<tr class="border-b border-slate-50 dark:border-slate-800/50 last:border-0">
																	<td class="py-1.5 pr-2 text-slate-700 dark:text-slate-200">
																		<div class="font-medium">{row.app_name || row.bridge_name || row.external_account_id}</div>
																		{#if row.bridge_org}
																			<div class="text-[10px] text-slate-400">{row.bridge_org}</div>
																		{/if}
																	</td>
																	<td class="py-1.5 pr-2 text-right font-mono {row.balance_differs ? 'text-amber-700 dark:text-amber-300 font-semibold' : 'text-slate-600 dark:text-slate-300'}">
																		{row.bridge_balance ?? '—'}
																	</td>
																	<td class="py-1.5 pr-2 text-right font-mono text-slate-600 dark:text-slate-300">
																		{row.app_balance ?? '—'}
																	</td>
																	<td class="py-1.5 pr-2 text-slate-600 dark:text-slate-300 whitespace-nowrap">
																		{row.bridge_balance_date ? row.bridge_balance_date.slice(0, 10) : '—'}
																	</td>
																	{#if probeResult.mode === 'full'}
																		<td class="py-1.5 pr-2 whitespace-nowrap {row.bridge_has_newer_tx ? 'text-emerald-700 dark:text-emerald-400 font-semibold' : 'text-slate-600 dark:text-slate-300'}">
																			{row.bridge_newest_tx_date ? row.bridge_newest_tx_date.slice(0, 10) : 'none'}
																		</td>
																		<td class="py-1.5 pr-2 whitespace-nowrap text-slate-600 dark:text-slate-300">
																			{row.app_newest_tx_date ? row.app_newest_tx_date.slice(0, 10) : 'never'}
																		</td>
																		<td class="py-1.5 pr-2 text-right whitespace-nowrap text-slate-600 dark:text-slate-300">
																			{row.bridge_tx_count} / {row.app_tx_count_in_window}
																		</td>
																	{/if}
																	<td class="py-1.5 whitespace-nowrap">
																		{#if row.missing_from_bridge}
																			<span class="px-1.5 py-0.5 rounded bg-rose-100 text-rose-700 dark:bg-rose-500/20 dark:text-rose-300 text-[10px] font-semibold">
																				Missing on bridge
																			</span>
																		{:else if !row.linked}
																			<span class="px-1.5 py-0.5 rounded bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-300 text-[10px] font-semibold">
																				Unlinked
																			</span>
																		{:else if row.bridge_has_newer_tx}
																			<span class="px-1.5 py-0.5 rounded bg-emerald-100 text-emerald-700 dark:bg-emerald-500/20 dark:text-emerald-300 text-[10px] font-semibold">
																				Bridge has newer tx
																			</span>
																		{:else if row.balance_differs}
																			<span class="px-1.5 py-0.5 rounded bg-amber-100 text-amber-700 dark:bg-amber-500/20 dark:text-amber-300 text-[10px] font-semibold">
																				Balance differs
																			</span>
																		{:else}
																			<span class="px-1.5 py-0.5 rounded bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-300 text-[10px] font-semibold">
																				In sync
																			</span>
																		{/if}
																	</td>
																</tr>
															{/each}
														</tbody>
													</table>
												</div>
											{/if}

											<div class="pt-1 space-y-1.5">
												<div class="flex items-center gap-3">
													<button
														type="button"
														onclick={() => (probeRawOpen = !probeRawOpen)}
														data-testid="toggle-probe-raw-json"
														class="text-[11px] font-semibold text-slate-600 dark:text-slate-300 hover:underline"
													>
														{probeRawOpen ? 'Hide raw response JSON' : 'Show raw response JSON'}
													</button>
													{#if probeRawOpen && probeResult.raw_json}
														<button
															type="button"
															onclick={handleCopyProbeRaw}
															class="text-[11px] font-semibold text-emerald-700 dark:text-emerald-400 hover:underline"
														>
															{probeRawCopied ? 'Copied!' : 'Copy JSON'}
														</button>
													{/if}
													{#if probeResult.raw_json_truncated}
														<span class="text-[10px] text-amber-600 dark:text-amber-400">
															(truncated to 256 KB)
														</span>
													{/if}
												</div>
												{#if probeRawOpen}
													<pre
														data-testid="live-probe-raw-json"
														class="max-h-72 overflow-auto rounded-lg border border-slate-200 dark:border-slate-700 bg-slate-50 dark:bg-slate-950 p-2.5 text-[11px] font-mono text-slate-700 dark:text-slate-300 whitespace-pre-wrap break-all"
													>{formatProbeRawJson(probeResult.raw_json)}</pre>
												{/if}
											</div>
										</div>
									{/if}
								</div>
							{/if}
						{:else}
							<button type="button" onclick={() => void loadFeedDiagnostics()} class="text-xs font-semibold text-emerald-700 dark:text-emerald-400">
								Retry
							</button>
						{/if}
					</div>
				{/if}

				{#if demo.simplefin.last_sync_status === 'ERROR'}
					<div
						data-testid="simplefin-last-sync-error"
						class="rounded-lg border border-rose-200 dark:border-rose-500/30 bg-rose-50 dark:bg-rose-500/10 p-3 text-xs text-rose-800 dark:text-rose-200 space-y-1"
					>
						<p class="font-semibold">Last Sync Failed</p>
						<p>{demo.simplefin.last_sync_error || 'Bank sync encountered an error.'}</p>
						<p class="text-[11px] text-rose-700/90 dark:text-rose-300/90">
							Tap Sync Now to retry, or reconnect SimpleFIN if your bank credentials expired.
						</p>
					</div>
				{/if}

				{#if demo.simplefin.last_sync_warnings.length > 0}
					<div class="rounded-lg border border-amber-200 dark:border-amber-500/30 bg-amber-50 dark:bg-amber-500/10 p-3 text-xs text-amber-800 dark:text-amber-200">
						<p class="font-semibold mb-1">Last Sync Warnings</p>
						<ul class="list-disc list-inside space-y-0.5">
							{#each demo.simplefin.last_sync_warnings as warn, idx (idx)}
								<li>{warn}</li>
							{/each}
						</ul>
					</div>
				{/if}

				{#if bankError}
					<div class="rounded-lg border border-rose-200 dark:border-rose-500/30 bg-rose-50 dark:bg-rose-500/10 px-3 py-2 text-xs text-rose-700 dark:text-rose-300">
						{bankError}
					</div>
				{/if}

				{#if demo.syncStatus !== 'idle'}
					<p class="text-xs text-slate-600 dark:text-slate-300">
						Sync status: <span class="font-medium">{demo.syncMessage}</span>
					</p>
				{/if}

				<div class="flex flex-wrap items-center gap-2 pt-1">
					{#if workspace.canEdit}
						<button
							type="button"
							disabled={isSyncing}
							onclick={() => void demo.triggerSyncAndPoll()}
							class="px-3 py-1.5 rounded-lg text-xs font-semibold bg-emerald-600 hover:bg-emerald-500 disabled:opacity-50 text-white"
						>
							{isSyncing ? 'Syncing...' : 'Sync Now'}
						</button>
					{/if}
					{#if workspace.isOwner}
						<button
							type="button"
							onclick={() => (simplefinModalOpen = true)}
							class="px-3 py-1.5 rounded-lg text-xs font-medium border border-slate-200 dark:border-slate-700 bg-slate-50 hover:bg-slate-100 dark:bg-slate-800 dark:hover:bg-slate-700 text-slate-800 dark:text-slate-200"
						>
							{demo.simplefin.connected && !demo.isDemo ? 'Manage / Link Accounts' : 'Connect SimpleFIN'}
						</button>

						{#if demo.simplefin.connected}
							{#if confirmDisconnect}
								<button
									type="button"
									disabled={disconnecting}
									onclick={handleDisconnect}
									class="px-3 py-1.5 rounded-lg text-xs font-semibold bg-rose-600 hover:bg-rose-500 text-white"
								>
									{disconnecting ? 'Disconnecting...' : 'Confirm Disconnect'}
								</button>
								<button
									type="button"
									onclick={() => (confirmDisconnect = false)}
									class="px-3 py-1.5 rounded-lg text-xs text-slate-500 hover:text-slate-800 dark:text-slate-400 dark:hover:text-slate-200"
								>
									Cancel
								</button>
							{:else}
								<button
									type="button"
									onclick={() => (confirmDisconnect = true)}
									class="px-3 py-1.5 rounded-lg text-xs font-medium text-rose-600 dark:text-rose-400 hover:bg-rose-50 dark:hover:bg-rose-500/10"
								>
									Disconnect
								</button>
							{/if}
						{/if}
					{:else}
						<span class="text-xs text-slate-500 dark:text-slate-400">
							Only the workspace owner can configure bank connections.
						</span>
					{/if}
				</div>

				{#if !demo.isDemo && plaidStatus}
					<div class="pt-3 border-t border-slate-100 dark:border-slate-800 flex flex-wrap items-center justify-between gap-2 text-xs">
						<div>
							<span class="font-semibold text-slate-800 dark:text-slate-200">Plaid &amp; Venmo:</span>
							<span class="text-slate-500 dark:text-slate-400 ml-1">
								{#if !plaidStatus.configured}
									Not configured — contact your platform administrator to enable Plaid
								{:else if !plaidStatus.plaid_enabled}
									Disabled for workspace — contact your platform administrator to enable or add seats
								{:else if plaidStatus.active_items_count >= plaidStatus.max_allowed_items}
									{plaidStatus.active_items_count} / {plaidStatus.max_allowed_items} seats in use — contact your platform administrator to add more seats
								{:else}
									{plaidStatus.active_items_count} / {plaidStatus.max_allowed_items} seats in use
								{/if}
							</span>
						</div>
						<a
							href="/accounts"
							class="text-xs font-medium text-emerald-600 dark:text-emerald-400 hover:underline"
						>
							Manage in Accounts &rarr;
						</a>
					</div>
				{/if}

				{#if privacyStatus}
					<div
						data-testid="settings-privacy-summary"
						class="pt-3 border-t border-slate-100 dark:border-slate-800 flex flex-wrap items-center justify-between gap-2 text-xs"
					>
						<div>
							<span class="font-semibold text-slate-800 dark:text-slate-200">Privacy.com:</span>
							<span class="text-slate-500 dark:text-slate-400 ml-1">
								{#if privacyStatus.connected}
									Connected{#if privacyStatus.last_synced_at}
										· Last synced {formatTimestamp(privacyStatus.last_synced_at)}
									{/if}
								{:else}
									Not connected
								{/if}
							</span>
						</div>
						<a
							href="/accounts"
							class="text-xs font-medium text-emerald-600 dark:text-emerald-400 hover:underline"
						>
							Manage in Accounts &rarr;
						</a>
					</div>
				{/if}
			</section>

			<!-- Section 3: Workspace -->
			<section
				id="workspace"
				data-tip-anchor="settings-workspace"
				class="rounded-2xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-5 space-y-4 shadow-xs"
			>
				<div class="flex flex-wrap items-center justify-between gap-2">
					<div>
						<h3 class="text-base font-bold text-slate-900 dark:text-white">Workspace</h3>
						<p class="text-xs text-slate-500 dark:text-slate-400">
							Active workspace identity and inbound receipt forwarding alias
						</p>
					</div>
					<span
						class="px-2.5 py-0.5 rounded-full text-[11px] font-semibold {demo.isDemo
							? 'bg-amber-100 text-amber-800 dark:bg-amber-500/20 dark:text-amber-300'
							: 'bg-slate-100 text-slate-700 dark:bg-slate-800 dark:text-slate-300'}"
					>
						{demo.isDemo ? 'Demo Sandbox' : 'Personal Workspace'}
					</span>
				</div>

				<form onsubmit={handleSaveWorkspace} class="flex flex-col sm:flex-row sm:items-end gap-2">
					<div class="flex-1 min-w-0">
						<label for="ws-name-input" class="block text-[13px] font-medium text-slate-700 dark:text-slate-300 mb-1">
							Workspace Name
						</label>
						<input
							id="ws-name-input"
							type="text"
							bind:value={workspaceNameInput}
							maxlength="255"
							disabled={!workspace.isOwner}
							required
							class="w-full rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-950 px-3 py-2 text-base sm:text-sm text-slate-900 dark:text-slate-100 disabled:opacity-60"
						/>
					</div>
					{#if workspace.isOwner}
						<button
							type="submit"
							disabled={savingWorkspace || !workspaceNameInput.trim()}
							class="w-full sm:w-auto px-4 py-2 rounded-lg text-[13px] font-semibold bg-slate-900 hover:bg-slate-800 dark:bg-slate-100 dark:hover:bg-white text-white dark:text-slate-900 disabled:opacity-50"
						>
							{savingWorkspace ? 'Saving...' : 'Save Name'}
						</button>
					{/if}
				</form>

				{#if workspaceFeedback}
					<p class="text-[13px] text-emerald-600 dark:text-emerald-400">{workspaceFeedback}</p>
				{/if}
				{#if workspaceError}
					<p class="text-[13px] text-rose-600 dark:text-rose-400">{workspaceError}</p>
				{/if}

				<div class="space-y-1.5 pt-1">
					<span class="block text-[13px] font-medium text-slate-700 dark:text-slate-300">
						Inbound Receipt Email Alias
					</span>
					<div class="flex flex-col sm:flex-row sm:items-center gap-2">
						<code class="px-3 py-2 rounded-lg border border-slate-200 dark:border-slate-800 bg-slate-50 dark:bg-slate-950 text-[13px] font-mono text-slate-800 dark:text-slate-200 break-all">
							{activeReceiptAlias || '—'}
						</code>
						<button
							type="button"
							onclick={handleCopyAlias}
							disabled={!activeReceiptAlias}
							class="w-full sm:w-auto px-3.5 py-2 rounded-lg text-[13px] font-medium border border-slate-200 dark:border-slate-700 hover:bg-slate-100 dark:hover:bg-slate-800 text-slate-700 dark:text-slate-200"
						>
							{copiedAlias ? 'Copied!' : 'Copy'}
						</button>
					</div>
				</div>

				{#if auth.user}
					<div class="pt-3 border-t border-slate-100 dark:border-slate-800 flex flex-wrap items-center justify-between gap-2 text-[13px] text-slate-500 dark:text-slate-400">
						<span>
							Signed in as <span class="font-medium text-slate-800 dark:text-slate-200">{auth.user.email || auth.user.id}</span>
						</span>
						<button
							type="button"
							data-testid="settings-signout-btn"
							onclick={() => {
								demo.resetOnLogout();
								navBadges.reset();
								workspace.resetOnLogout();
								void auth.logout();
							}}
							class="md:hidden px-3 py-1.5 rounded-lg text-[13px] font-semibold border border-slate-200 dark:border-slate-700 text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800"
						>
							Sign Out
						</button>
					</div>
				{/if}
			</section>

			<!-- Section 3b: Household Sharing -->
			<HouseholdSection />

			<!-- Section 3c: Receipt Forwarding & Gmail Setup -->
			<section
				id="receipts"
				data-tip-anchor="settings-receipts"
				class="rounded-2xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-5 space-y-4 shadow-xs"
			>
				<div class="flex flex-wrap items-center justify-between gap-2">
					<div>
						<h3 class="text-base font-bold text-slate-900 dark:text-white">
							Receipt Forwarding &amp; Gmail Setup
						</h3>
						<p class="text-xs text-slate-500 dark:text-slate-400">
							Forward retailer order confirmations from Gmail via Cloudflare Email Routing to automatically parse itemized receipts.
						</p>
					</div>
					{#if receiptSettings}
						<span
							class="px-2.5 py-0.5 rounded-full text-[11px] font-semibold {receiptSettings.enabled
								? 'bg-emerald-100 text-emerald-800 dark:bg-emerald-500/20 dark:text-emerald-300'
								: 'bg-slate-100 text-slate-700 dark:bg-slate-800 dark:text-slate-300'}"
						>
							{receiptSettings.enabled ? 'Webhook Active' : 'Webhook Not Configured'}
						</span>
					{/if}
				</div>

				{#if receiptSettings && !receiptSettings.enabled}
					<p class="text-xs text-amber-800 dark:text-amber-200 bg-amber-50 dark:bg-amber-500/10 border border-amber-200 dark:border-amber-500/30 rounded-lg px-3 py-2">
						Inbound email ingestion is currently disabled on the server. Set <code class="font-mono">RECEIPT_WEBHOOK_SECRET</code> and <code class="font-mono">RECEIPT_DOMAIN</code> to receive forwarded emails.
					</p>
				{/if}

				{#if receiptError}
					<p class="text-xs text-rose-600 dark:text-rose-400">{receiptError}</p>
				{/if}

				{#if receiptSettings?.latest_verification_code || safeVerificationLink}
					<div
						data-testid="gmail-verification-banner"
						class="rounded-xl border border-emerald-200 dark:border-emerald-500/40 bg-emerald-50 dark:bg-emerald-500/10 p-3.5 flex flex-wrap items-center justify-between gap-3"
					>
						<div class="space-y-0.5 min-w-0">
							{#if receiptSettings?.latest_verification_code}
								<p class="text-xs font-semibold text-emerald-900 dark:text-emerald-200">
									Gmail verification code detected:
									<span class="font-mono text-sm tracking-wider ml-1">{receiptSettings.latest_verification_code}</span>
								</p>
							{:else}
								<p class="text-xs font-semibold text-emerald-900 dark:text-emerald-200">
									Gmail verification link detected
								</p>
							{/if}
							{#if safeVerificationLink}
								<p class="text-[11px] text-emerald-800 dark:text-emerald-200 break-all">
									Click <strong>Confirm in Gmail</strong> below to finish verifying forwarding.
								</p>
							{/if}
							{#if receiptSettings?.verification_received_at}
								<p class="text-[11px] text-emerald-700 dark:text-emerald-300">
									Received {formatTimestamp(receiptSettings.verification_received_at)}
								</p>
							{/if}
						</div>
						<div class="flex flex-wrap items-center gap-2">
							{#if safeVerificationLink}
								<a
									href={safeVerificationLink}
									target="_blank"
									rel="noopener noreferrer"
									data-testid="gmail-confirm-link"
									class="px-3 py-1.5 rounded-lg text-xs font-semibold bg-emerald-600 hover:bg-emerald-500 text-white"
								>
									Confirm in Gmail ↗
								</a>
								<button
									type="button"
									onclick={handleCopyVerificationLink}
									class="px-2.5 py-1.5 rounded-lg text-xs font-medium border border-emerald-300 dark:border-emerald-700 text-emerald-800 dark:text-emerald-200 hover:bg-emerald-100 dark:hover:bg-emerald-500/20"
								>
									{copiedVerificationLink ? 'Copied Link!' : 'Copy Link'}
								</button>
							{/if}
							{#if receiptSettings?.latest_verification_code}
								<button
									type="button"
									onclick={handleCopyVerificationCode}
									class="px-3 py-1.5 rounded-lg text-xs font-semibold bg-emerald-600 hover:bg-emerald-500 text-white"
								>
									{copiedVerificationCode ? 'Copied!' : 'Copy Code'}
								</button>
							{/if}
							{#if workspace.canEdit}
								<button
									type="button"
									onclick={handleDismissVerification}
									disabled={dismissingVerification}
									class="px-2.5 py-1.5 rounded-lg text-xs font-medium border border-emerald-300 dark:border-emerald-700 text-emerald-800 dark:text-emerald-200 hover:bg-emerald-100 dark:hover:bg-emerald-500/20 disabled:opacity-50"
								>
									{dismissingVerification ? 'Dismissing...' : 'Dismiss'}
								</button>
							{/if}
						</div>
					</div>
				{/if}

				<div class="space-y-2">
					<span class="block text-xs font-medium text-slate-700 dark:text-slate-300">
						Your Workspace Forwarding Address
					</span>
					<div class="flex flex-wrap items-center gap-2">
						<code
							data-testid="receipt-forwarding-alias"
							class="px-2.5 py-1.5 rounded-lg border border-slate-200 dark:border-slate-800 bg-slate-50 dark:bg-slate-950 text-xs font-mono text-slate-800 dark:text-slate-200 break-all"
						>
							{activeReceiptAlias || '—'}
						</code>
						<button
							type="button"
							onclick={handleCopyAlias}
							disabled={!activeReceiptAlias}
							class="px-2.5 py-1.5 rounded-lg text-xs font-medium border border-slate-200 dark:border-slate-700 hover:bg-slate-100 dark:hover:bg-slate-800 text-slate-700 dark:text-slate-200 disabled:opacity-50"
						>
							{copiedAlias ? 'Copied!' : 'Copy Alias'}
						</button>
						<button
							type="button"
							onclick={handleDownloadGmailFilter}
							disabled={!activeReceiptAlias}
							data-testid="download-gmail-filter-btn"
							class="px-3 py-1.5 rounded-lg text-xs font-semibold bg-slate-900 hover:bg-slate-800 dark:bg-slate-100 dark:hover:bg-white text-white dark:text-slate-900 disabled:opacity-50"
						>
							Download Gmail Filter (.xml)
						</button>
					</div>
				</div>

				<div class="flex flex-wrap items-center gap-2 pt-1">
					<button
						type="button"
						onclick={() => void refreshReceiptSettings()}
						disabled={receiptLoading}
						class="px-3 py-1.5 rounded-lg text-xs font-medium border border-slate-200 dark:border-slate-700 hover:bg-slate-100 dark:hover:bg-slate-800 text-slate-700 dark:text-slate-200 disabled:opacity-50"
					>
						{receiptLoading ? 'Checking...' : 'Check for Gmail Code'}
					</button>
					<button
						type="button"
						onclick={() => (waitingForVerification = !waitingForVerification)}
						class="px-3 py-1.5 rounded-lg text-xs font-medium border {waitingForVerification
							? 'border-emerald-300 dark:border-emerald-700 bg-emerald-50 dark:bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'
							: 'border-slate-200 dark:border-slate-700 hover:bg-slate-100 dark:hover:bg-slate-800 text-slate-700 dark:text-slate-200'}"
					>
						{waitingForVerification ? 'Auto-Checking Every 10s (Stop)' : 'Auto-Check While Waiting'}
					</button>
				</div>

				<ol class="list-decimal list-inside space-y-1 text-xs text-slate-600 dark:text-slate-400 pt-1 border-t border-slate-100 dark:border-slate-800">
					<li>Copy your forwarding address above and add it under <strong>Gmail &rarr; Settings &rarr; Forwarding and POP/IMAP</strong>.</li>
					<li>Click <strong>Check for Gmail Code</strong> (or enable auto-check), then click <strong>Confirm in Gmail</strong> (or paste the code into Gmail if prompted).</li>
					<li>Download the Gmail filter <code class="font-mono">.xml</code> file and import it under <strong>Gmail &rarr; Filters and Blocked Addresses &rarr; Import filters</strong>.</li>
				</ol>
			</section>

			<!-- Section 4: Appearance -->
			<section
				id="appearance"
				class="rounded-2xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-5 space-y-3 shadow-xs"
			>
				<div>
					<h3 class="text-base font-bold text-slate-900 dark:text-white">Appearance</h3>
					<p class="text-xs text-slate-500 dark:text-slate-400">
						Choose your color scheme or follow your operating system preference
					</p>
				</div>

				<div class="inline-flex rounded-xl border border-slate-200 dark:border-slate-800 bg-slate-50 dark:bg-slate-950 p-1 gap-1">
					{#each [
						{ id: 'light', label: 'Light' },
						{ id: 'dark', label: 'Dark' },
						{ id: 'system', label: 'System' }
					] as opt (opt.id)}
						<button
							type="button"
							onclick={() => theme.setMode(opt.id as 'light' | 'dark' | 'system')}
							aria-pressed={themeMode === opt.id}
							class="px-3.5 py-1.5 rounded-lg text-xs font-semibold transition-colors {themeMode === opt.id
								? 'bg-emerald-600 text-white shadow-xs'
								: 'text-slate-600 dark:text-slate-300 hover:bg-white dark:hover:bg-slate-800'}"
						>
							{opt.label}
						</button>
					{/each}
				</div>

				{#if pwaInstall.canInstall || pwaInstall.statusMessage}
					<div class="pt-3 border-t border-slate-100 dark:border-slate-800 flex flex-wrap items-center justify-between gap-3">
						<div>
							<p class="text-xs font-semibold text-slate-800 dark:text-slate-200">Install App</p>
							<p class="text-xs text-slate-500 dark:text-slate-400">
								Install Kingdon Finance to your home screen or desktop for offline-ready access.
							</p>
							{#if pwaInstall.statusMessage}
								<p role="status" class="text-xs font-medium text-emerald-600 dark:text-emerald-400 mt-1">
									{pwaInstall.statusMessage}
								</p>
							{/if}
						</div>
						{#if pwaInstall.canInstall}
							<button
								type="button"
								data-testid="settings-install-app-btn"
								aria-disabled={pwaInstall.installing ? 'true' : undefined}
								onclick={() => {
									if (!pwaInstall.installing) void pwaInstall.promptInstall();
								}}
								class="px-3.5 py-1.5 rounded-lg text-xs font-semibold bg-emerald-600 hover:bg-emerald-500 text-white aria-disabled:opacity-50"
							>
								{pwaInstall.installing ? 'Installing...' : 'Install App'}
							</button>
						{/if}
					</div>
				{/if}
			</section>

			<!-- Section 5: Push Notifications -->
			<section
				id="notifications"
				class="rounded-2xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-5 space-y-4 shadow-xs"
			>
				<div class="flex flex-wrap items-start justify-between gap-3">
					<div>
						<h3 class="text-base font-bold text-slate-900 dark:text-white">Push Notifications</h3>
						<p class="text-xs text-slate-500 dark:text-slate-400">
							Receive alerts for category spending limits, credit card statement due dates, and bank sync warnings
						</p>
					</div>

					<span
						data-testid="settings-push-status-pill"
						class="px-2.5 py-1 rounded-full text-[11px] font-semibold {pushSubscribed
							? 'bg-emerald-100 text-emerald-800 dark:bg-emerald-500/20 dark:text-emerald-300'
							: !pushConfig?.enabled
								? 'bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-400'
								: pushEnv.permission === 'denied'
									? 'bg-rose-100 text-rose-800 dark:bg-rose-500/20 dark:text-rose-300'
									: pushEnv.supportReason === 'ios_requires_install'
										? 'bg-amber-100 text-amber-800 dark:bg-amber-500/20 dark:text-amber-300'
										: 'bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-400'}"
					>
						{#if pushLoading}
							Checking...
						{:else if pushSubscribed}
							Enabled
						{:else if !pushConfig?.enabled}
							Not Configured
						{:else if pushEnv.supportReason === 'ios_requires_install'}
							Install PWA (iOS)
						{:else if pushEnv.permission === 'denied'}
							Blocked
						{:else if pushEnv.supportReason === 'unsupported_browser'}
							Not Supported
						{:else}
							Off
						{/if}
					</span>
				</div>

				{#if pushError}
					<div class="rounded-lg border border-rose-200 dark:border-rose-500/30 bg-rose-50 dark:bg-rose-500/10 px-3 py-2 text-xs text-rose-700 dark:text-rose-300">
						{pushError}
					</div>
				{/if}

				{#if !pushLoading && !pushConfig?.enabled}
					<p class="text-xs text-slate-500 dark:text-slate-400">
						Web Push notifications are disabled on this server because VAPID keys are not configured.
					</p>
				{:else if !pushLoading && pushEnv.supportReason === 'ios_requires_install'}
					<p class="text-xs text-amber-800 dark:text-amber-200">
						On iOS, add Kingdon Finance to your Home Screen via Safari Share &rarr; Add to Home Screen before enabling alerts.
					</p>
				{/if}

				<div class="flex flex-wrap items-center gap-2 pt-1">
					{#if pushSubscribed}
						<button
							type="button"
							disabled={disablingPush}
							onclick={() => void handleDisablePush()}
							data-testid="settings-disable-push-btn"
							class="px-3 py-1.5 rounded-lg text-xs font-medium text-rose-600 dark:text-rose-400 border border-rose-200 dark:border-rose-500/30 hover:bg-rose-50 dark:hover:bg-rose-500/10 disabled:opacity-50"
						>
							{disablingPush ? 'Disabling...' : 'Disable Alerts on This Device'}
						</button>
					{:else if pushConfig?.enabled}
						<button
							type="button"
							disabled={pushLoading}
							onclick={() => {
								pushEnv = detectPushEnvironment();
								pushModalOpen = true;
							}}
							data-testid="settings-open-push-modal-btn"
							class="px-3 py-1.5 rounded-lg text-xs font-semibold bg-emerald-600 hover:bg-emerald-500 disabled:opacity-50 text-white"
						>
							Enable Alerts
						</button>
					{/if}
				</div>
			</section>

			<!-- Section: Onboarding Tips -->
			<section
				id="onboarding-tips"
				data-tip-anchor="settings-tips-reset"
				class="rounded-2xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-5 space-y-4 shadow-xs"
			>
				<div class="flex flex-wrap items-start justify-between gap-4">
					<div class="space-y-1 max-w-xl">
						<h3 class="text-base font-bold text-slate-900 dark:text-white">
							Onboarding Tips
						</h3>
						<p class="text-xs text-slate-500 dark:text-slate-400">
							Guided walkthrough tips highlight key features across your budget, accounts, rules, receipts, and settings.
							{#if tips.dismissed.length > 0}
								<span>({tips.dismissed.length} {tips.dismissed.length === 1 ? 'tip' : 'tips'} dismissed)</span>
							{/if}
						</p>
					</div>

					<label class="inline-flex items-center gap-2.5 cursor-pointer select-none shrink-0">
						<span class="text-xs font-semibold text-slate-700 dark:text-slate-200">
							{tips.disabled ? 'Tips Hidden' : 'Tips Enabled'}
						</span>
						<input
							type="checkbox"
							{...({ switch: '' } as Record<string, unknown>)}
							checked={!tips.disabled}
							onchange={(e) => {
								const enabled = (e.currentTarget as HTMLInputElement).checked;
								tipsFeedback = '';
								void tips.setDisabled(!enabled);
							}}
							data-testid="settings-tips-toggle"
							class="demo-switch bg-slate-300 dark:bg-slate-700 checked:bg-emerald-600"
						/>
					</label>
				</div>

				{#if tipsFeedback}
					<div class="rounded-lg border border-emerald-200 dark:border-emerald-500/30 bg-emerald-50 dark:bg-emerald-500/10 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-300">
						{tipsFeedback}
					</div>
				{/if}

				<div class="flex items-center gap-2">
					<button
						type="button"
						onclick={async () => {
							await tips.reset();
							tipsFeedback = 'Onboarding tips have been reset and re-enabled.';
						}}
						data-testid="settings-tips-reset-btn"
						class="px-3 py-1.5 rounded-lg text-xs font-semibold border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-700 dark:text-slate-200 hover:bg-slate-50 dark:hover:bg-slate-800 transition-colors"
					>
						Reset onboarding tips
					</button>
				</div>
			</section>

			<!-- Section: Budget Maintenance -->
			<section
				id="budget-maintenance"
				class="rounded-2xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 p-5 space-y-4 shadow-xs"
			>
				<div class="space-y-1 max-w-xl">
					<h3 class="text-base font-bold text-slate-900 dark:text-white">
						Budget Maintenance
					</h3>
					<p class="text-xs text-slate-500 dark:text-slate-400">
						Delete all budget data (category budgets, planned incomes, reallocations, and metadata) for months after the current month. Current and past months are not affected.
					</p>
				</div>

				{#if futureBudgetsError}
					<div class="rounded-lg border border-rose-200 dark:border-rose-500/30 bg-rose-50 dark:bg-rose-500/10 px-3 py-2 text-xs text-rose-700 dark:text-rose-300">
						{futureBudgetsError}
					</div>
				{/if}

				{#if futureBudgetsFeedback}
					<div class="rounded-lg border border-emerald-200 dark:border-emerald-500/30 bg-emerald-50 dark:bg-emerald-500/10 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-300">
						{futureBudgetsFeedback}
					</div>
				{/if}

				<div class="flex items-center gap-2">
					{#if confirmDeleteFutureBudgets}
						<button
							type="button"
							disabled={deletingFutureBudgets}
							onclick={handleDeleteFutureBudgets}
							data-testid="confirm-delete-future-budgets-btn"
							class="px-3 py-1.5 rounded-lg text-xs font-semibold bg-rose-600 hover:bg-rose-500 disabled:opacity-50 text-white"
						>
							{deletingFutureBudgets ? 'Deleting...' : 'Confirm Delete Future Budgets'}
						</button>
						<button
							type="button"
							disabled={deletingFutureBudgets}
							onclick={() => (confirmDeleteFutureBudgets = false)}
							class="px-3 py-1.5 rounded-lg text-xs text-slate-700 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800"
						>
							Cancel
						</button>
					{:else}
						<button
							type="button"
							onclick={() => (confirmDeleteFutureBudgets = true)}
							data-testid="delete-future-budgets-btn"
							class="px-3 py-1.5 rounded-lg text-xs font-semibold border border-rose-300 dark:border-rose-500/40 bg-white dark:bg-slate-900 text-rose-700 dark:text-rose-300 hover:bg-rose-50 dark:hover:bg-rose-500/15"
						>
							Delete Future Month Budgets
						</button>
					{/if}
				</div>
			</section>

			<div
				data-testid="settings-system-version"
				class="pt-2 pb-4 text-center text-[11px] font-mono text-slate-400 dark:text-slate-500"
			>
				Kingdon Finance · System Version {appVersion}
			</div>
		</div>
	</div>
</div>

<SimpleFINSetupModal
	open={simplefinModalOpen}
	{existingAccounts}
	linkedExternalIds={linkedSimpleFINIds}
	onClose={() => (simplefinModalOpen = false)}
	onLinked={() => {
		void demo.load();
		void refreshLinkedAccounts();
	}}
/>

<PushPromptModal
	open={pushModalOpen}
	vapidPublicKey={pushConfig?.vapid_public_key ?? ''}
	serverEnabled={pushConfig?.enabled ?? false}
	environment={pushEnv}
	onClose={() => (pushModalOpen = false)}
	onSubscribed={() => {
		pushSubscribed = true;
		pushEnv = detectPushEnvironment();
	}}
/>

<style>
	.demo-switch {
		appearance: none;
		width: 2.75rem;
		height: 1.5rem;
		border-radius: 9999px;
		position: relative;
		cursor: pointer;
		accent-color: rgb(5 150 105);
		transition: background-color 150ms ease;
	}
	.demo-switch::after {
		content: '';
		position: absolute;
		top: 0.125rem;
		left: 0.125rem;
		width: 1.25rem;
		height: 1.25rem;
		border-radius: 9999px;
		background: white;
		box-shadow: 0 1px 2px rgb(0 0 0 / 0.25);
		transition: transform 150ms ease;
	}
	.demo-switch:checked::after {
		transform: translateX(1.25rem);
	}
	.demo-switch:focus-visible {
		outline: 3px solid rgb(5 150 105);
		outline-offset: 3px;
	}
	.demo-switch:disabled {
		opacity: 0.5;
		cursor: not-allowed;
	}
</style>

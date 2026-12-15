<script lang="ts">
	import '../app.css';
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import DemoSimulatorDrawer from '$lib/components/demo/DemoSimulatorDrawer.svelte';
	import PushPromptModal from '$lib/components/notifications/PushPromptModal.svelte';
	import InstallPromptBanner from '$lib/components/pwa/InstallPromptBanner.svelte';
	import Coachmark from '$lib/components/tips/Coachmark.svelte';
	import WorkspaceSwitcher from '$lib/components/WorkspaceSwitcher.svelte';
	import {
		detectPushEnvironment,
		dismissPushPrompt,
		fetchPushConfig,
		getExistingPushSubscription,
		isPushPromptDismissed,
		shouldShowPushOnboardingModal,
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
	import { getAppVersion } from '$lib/config';
	import { deriveSimpleFINSyncAlert } from '$lib/utils/syncHealth';

	let { children } = $props();
	const appVersion = getAppVersion();

	const PUBLIC_PATHS = ['/login', '/auth/callback', '/auth/silent-callback', '/invite', '/signup'];

	let currentPath = $derived(page.url.pathname);
	let isSilentCallbackRoute = $derived(currentPath.startsWith('/auth/silent-callback'));
	let isBudgetRoute = $derived(currentPath === '/budget' || currentPath.startsWith('/budget/'));
	let isBudgetActive = $derived(currentPath === '/' || currentPath.startsWith('/budget'));
	let isInsightsActive = $derived(currentPath.startsWith('/insights'));
	let isAccountsActive = $derived(currentPath.startsWith('/accounts'));
	let isRulesActive = $derived(currentPath.startsWith('/rules'));
	let isReceiptsActive = $derived(currentPath.startsWith('/receipts'));
	let isSettingsActive = $derived(currentPath.startsWith('/settings'));
	let isAdminActive = $derived(currentPath.startsWith('/admin'));
	let isPublicPath = $derived(PUBLIC_PATHS.some((p) => currentPath.startsWith(p)));
	let showMobileNav = $derived(auth.isAuthenticated && !auth.accountDisabled && !isPublicPath);
	let isSyncing = $derived(demo.syncStatus === 'running' || demo.syncStatus === 'retrying');
	let dismissedSyncAlertKey = $state<string | null>(null);
	let syncHealthAlert = $derived.by(() => {
		if (!auth.isAuthenticated || demo.isDemo) return null;
		const alert = deriveSimpleFINSyncAlert(demo.simplefin);
		if (!alert || alert.key === dismissedSyncAlertKey) return null;
		return alert;
	});

	let pushModalOpen = $state(false);
	let pushConfig = $state<PushServerConfig | null>(null);
	let pushEnv = $state<PushEnvironment>(detectPushEnvironment());
	let pushChecked = $state(false);
	let isOffline = $state(typeof navigator !== 'undefined' ? !navigator.onLine : false);

	async function maybePromptPushNotifications() {
		const env = detectPushEnvironment();
		pushEnv = env;
		if (isPushPromptDismissed()) {
			return;
		}
		try {
			const [cfg, existing] = await Promise.all([
				fetchPushConfig().catch(() => null),
				getExistingPushSubscription().catch(() => null)
			]);
			if (!cfg) return;
			pushConfig = cfg;
			if (shouldShowPushOnboardingModal(env, cfg.enabled, Boolean(existing), isPushPromptDismissed())) {
				pushModalOpen = true;
			}
		} catch {
			// Non-fatal onboarding probe
		}
	}

	onMount(() => {
		if (page.url.pathname.startsWith('/auth/silent-callback')) {
			return;
		}
		theme.init();
		const stopPwaInstall = pwaInstall.init();

		const onOnline = () => {
			isOffline = false;
		};
		const onOffline = () => {
			isOffline = true;
		};
		window.addEventListener('online', onOnline);
		window.addEventListener('offline', onOffline);

		const cleanups: Array<() => void> = [
			stopPwaInstall,
			() => {
				window.removeEventListener('online', onOnline);
				window.removeEventListener('offline', onOffline);
			}
		];
		if (typeof navigator !== 'undefined' && 'serviceWorker' in navigator) {
			const hadController = Boolean(navigator.serviceWorker.controller);
			let reloading = false;

			const onControllerChange = () => {
				if (hadController && !reloading && navigator.onLine !== false) {
					reloading = true;
					window.location.reload();
				}
			};
			const onVisibilityChange = () => {
				if (document.visibilityState === 'visible' && navigator.onLine !== false) {
					void navigator.serviceWorker.getRegistration().then((reg) => reg?.update().catch(() => {}));
				}
			};

			navigator.serviceWorker.addEventListener('controllerchange', onControllerChange);
			document.addEventListener('visibilitychange', onVisibilityChange);
			cleanups.push(() => {
				navigator.serviceWorker.removeEventListener('controllerchange', onControllerChange);
				document.removeEventListener('visibilitychange', onVisibilityChange);
			});
		}

		return () => {
			for (const fn of cleanups) fn();
		};
	});

	$effect(() => {
		const path = page.url.pathname;
		const offlineNow = isOffline;
		if (PUBLIC_PATHS.some((p) => path.startsWith(p))) {
			return;
		}
		void (async () => {
			await auth.ready();
			if (!auth.isAuthenticated && !offlineNow && auth.hasCachedSession) {
				await auth.tryRestoreSession();
			}
			if (!auth.isAuthenticated && !auth.canAccessOffline) {
				pushChecked = false;
				pushModalOpen = false;
				demo.resetOnLogout();
				navBadges.reset();
				tips.resetOnLogout();
				workspace.resetOnLogout();
				void goto('/login');
			} else if (auth.isAuthenticated) {
				if (!workspace.loaded && !workspace.loading) {
					void workspace.load().catch(() => {});
				}
				if (!demo.loaded && !demo.loading) {
					void demo.load().catch(() => {});
				}
				if (!tips.loaded && !tips.loading) {
					void tips.load().catch(() => {});
				}
				if (!pushChecked) {
					pushChecked = true;
					void maybePromptPushNotifications();
				}
			}
		})();
	});
</script>

{#if isSilentCallbackRoute}
	{@render children()}
{:else}
<div class="flex flex-col h-dvh w-full bg-canvas text-ink-primary overflow-hidden font-sans">
	{#if !isBudgetRoute}
		<header
			style="padding-top: env(safe-area-inset-top, 0px);"
			class="flex items-center justify-between gap-2 sm:gap-4 px-3 sm:px-6 bg-surface border-b border-border shrink-0 select-none"
		>
			<div class="flex items-center gap-2.5 sm:gap-6 min-w-0 flex-1">
				<a href="/budget" class="flex items-center gap-2.5 py-2.5 shrink-0 group">
					<img
						src="/icons/icon-192.png"
						alt="Kingdon Finance"
						class="w-8 h-8 rounded-lg object-cover group-hover:opacity-90 transition-opacity"
					/>
					<div class="hidden sm:block">
						<div class="flex items-center gap-1.5">
							<h1 class="text-sm font-bold leading-none tracking-tight text-ink-primary">
								Kingdon Finance
							</h1>
							<span
								data-testid="system-version-badge"
								title="System Version"
								class="text-[11px] font-mono font-medium px-1.5 py-0.5 rounded bg-subtle border border-border text-ink-muted leading-none"
							>
								{appVersion}
							</span>
						</div>
						<p class="text-xs text-ink-secondary mt-0.5">Zero-Based Ledger</p>
					</div>
				</a>

				<WorkspaceSwitcher />

				<nav aria-label="Primary" class="hidden md:flex items-center gap-1">
					<a
						href="/budget"
						aria-current={isBudgetActive ? 'page' : undefined}
						class="relative px-3 py-3.5 text-[13px] font-semibold transition-colors {isBudgetActive
							? 'text-accent-pop after:content-[""] after:absolute after:inset-x-2 after:bottom-0 after:h-0.5 after:rounded-full after:bg-accent-pop'
							: 'text-ink-secondary hover:text-ink-primary'}"
					>
						Budget
					</a>
					<a
						href="/insights"
						data-testid="insights-nav-link"
						aria-current={isInsightsActive ? 'page' : undefined}
						class="relative px-3 py-3.5 text-[13px] font-semibold transition-colors {isInsightsActive
							? 'text-accent-pop after:content-[""] after:absolute after:inset-x-2 after:bottom-0 after:h-0.5 after:rounded-full after:bg-accent-pop'
							: 'text-ink-secondary hover:text-ink-primary'}"
					>
						Insights
					</a>
					<a
						href="/accounts"
						aria-current={isAccountsActive ? 'page' : undefined}
						class="relative px-3 py-3.5 text-[13px] font-semibold transition-colors {isAccountsActive
							? 'text-accent-pop after:content-[""] after:absolute after:inset-x-2 after:bottom-0 after:h-0.5 after:rounded-full after:bg-accent-pop'
							: 'text-ink-secondary hover:text-ink-primary'}"
					>
						Accounts
					</a>
					<a
						href="/rules"
						aria-current={isRulesActive ? 'page' : undefined}
						class="relative inline-flex items-center gap-1.5 px-3 py-3.5 text-[13px] font-semibold transition-colors {isRulesActive
							? 'text-accent-pop after:content-[""] after:absolute after:inset-x-2 after:bottom-0 after:h-0.5 after:rounded-full after:bg-accent-pop'
							: 'text-ink-secondary hover:text-ink-primary'}"
					>
						<span>Rules</span>
						{#if navBadges.orphanedRulesCount > 0}
							<span class="inline-flex items-center justify-center min-w-[18px] h-[18px] px-1 rounded-full text-[11px] font-bold bg-amber-500 text-white">
								{navBadges.orphanedRulesCount}
							</span>
						{/if}
					</a>
					<a
						href="/receipts"
						data-testid="receipts-nav-link"
						aria-current={isReceiptsActive ? 'page' : undefined}
						class="relative inline-flex items-center gap-1.5 px-3 py-3.5 text-[13px] font-semibold transition-colors {isReceiptsActive
							? 'text-accent-pop after:content-[""] after:absolute after:inset-x-2 after:bottom-0 after:h-0.5 after:rounded-full after:bg-accent-pop'
							: 'text-ink-secondary hover:text-ink-primary'}"
					>
						<span>Receipts</span>
						{#if navBadges.unreviewedReceiptsCount > 0}
							<span class="inline-flex items-center justify-center min-w-[18px] h-[18px] px-1 rounded-full text-[11px] font-bold bg-accent-pop text-white">
								{navBadges.unreviewedReceiptsCount}
							</span>
						{/if}
					</a>
				</nav>
			</div>

			<div class="flex items-center gap-1.5 sm:gap-3 shrink-0">
				{#if auth.isAuthenticated && auth.isPlatformAdmin}
					<a
						href="/admin"
						aria-label="Platform Admin"
						title="Platform Admin"
						aria-current={isAdminActive ? 'page' : undefined}
						data-testid="admin-nav-link"
						class="p-2 rounded-lg border transition-colors {isAdminActive
							? 'border-accent-pop/60 bg-accent-tint text-accent-pop'
							: 'border-border bg-subtle hover:bg-surface-hover text-ink-secondary hover:text-ink-primary'}"
					>
						<svg class="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
							<path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z" />
						</svg>
					</a>
				{/if}

				{#if auth.isAuthenticated}
					<a
						href="/settings"
						aria-label="Settings"
						title="Settings"
						aria-current={isSettingsActive ? 'page' : undefined}
						data-testid="settings-nav-link"
						class="p-2 rounded-lg border transition-colors {isSettingsActive
							? 'border-accent-pop/60 bg-accent-tint text-accent-pop'
							: 'border-border bg-subtle hover:bg-surface-hover text-ink-secondary hover:text-ink-primary'}"
					>
						<svg class="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
							<circle cx="12" cy="12" r="3" />
							<path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z" />
						</svg>
					</a>
				{/if}

				<button
					type="button"
					onclick={() => theme.toggle()}
					aria-label={theme.effective === 'dark' ? 'Switch to light mode' : 'Switch to dark mode'}
					title={theme.effective === 'dark' ? 'Switch to light mode' : 'Switch to dark mode'}
					data-testid="theme-toggle-btn"
					class="p-2 rounded-lg border border-border bg-subtle hover:bg-surface-hover text-ink-secondary hover:text-ink-primary transition-colors"
				>
					{#if theme.effective === 'dark'}
						<!-- Sun icon -->
						<svg class="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true">
							<circle cx="12" cy="12" r="4" />
							<path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41" />
						</svg>
					{:else}
						<!-- Moon icon -->
						<svg class="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true">
							<path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" />
						</svg>
					{/if}
				</button>

				{#if auth.isAuthenticated}
					<span class="hidden lg:inline-block text-xs bg-subtle text-ink-secondary px-2.5 py-1 rounded-full border border-border font-mono">
						{auth.user?.email || auth.user?.id.slice(0, 8)}
					</span>
					<button
						type="button"
						onclick={() => {
							demo.resetOnLogout();
							navBadges.reset();
							tips.resetOnLogout();
							workspace.resetOnLogout();
							void auth.logout();
						}}
						class="hidden md:inline-flex text-[13px] text-ink-secondary hover:text-ink-primary px-2.5 py-1.5 rounded-md hover:bg-surface-hover transition-colors"
					>
						Sign Out
					</button>
				{:else}
					<a
						href="/login"
						class="text-xs bg-accent-primary hover:opacity-90 text-accent-primary-text font-medium px-3 py-1.5 rounded-md transition-opacity"
					>
						Sign In
					</a>
				{/if}
			</div>
		</header>
	{/if}

	{#if isOffline && auth.hasCachedSession}
		<div
			data-testid="offline-banner"
			class="flex flex-wrap items-center justify-between gap-2 px-4 sm:px-6 py-2 bg-amber-50 dark:bg-amber-950/50 border-b border-amber-200 dark:border-amber-800/70 text-xs shrink-0"
		>
			<span class="font-medium text-amber-900 dark:text-amber-200">
				Offline mode — viewing cached budget. New transactions queue locally and sync when you reconnect.
			</span>
		</div>
	{:else if auth.sessionExpired && !auth.isAuthenticated}
		<div
			data-testid="session-expired-banner"
			class="flex flex-wrap items-center justify-between gap-2 px-4 sm:px-6 py-2 bg-rose-50 dark:bg-rose-950/50 border-b border-rose-200 dark:border-rose-800/70 text-xs shrink-0"
		>
			<span class="font-semibold text-rose-900 dark:text-rose-200">
				Your session expired. Sign in again to keep syncing.
			</span>
			<a
				href="/login"
				data-testid="session-expired-signin"
				class="px-2.5 py-1 rounded-md font-semibold bg-rose-600 hover:bg-rose-500 text-white transition-colors"
			>
				Sign In
			</a>
		</div>
	{/if}

	{#if auth.isAuthenticated && demo.isDemo}
		<div
			data-testid="demo-mode-banner"
			class="flex flex-wrap items-center justify-between gap-2 px-4 sm:px-6 py-2 bg-amber-50 dark:bg-amber-950/50 border-b border-amber-200 dark:border-amber-800/70 text-xs shrink-0"
		>
			<div class="flex flex-wrap items-center gap-2 min-w-0">
				<span class="font-bold tracking-wide text-amber-900 dark:text-amber-200">
					DEMO MODE · Isolated Sandbox
				</span>
				{#if demo.unsyncedCount > 0}
					<span class="px-2 py-0.5 rounded-full text-[11px] font-semibold bg-amber-200/80 text-amber-950 dark:bg-amber-500/30 dark:text-amber-100">
						{demo.unsyncedCount} staged
					</span>
				{/if}
				{#if demo.syncStatus !== 'idle'}
					<span
						class="px-2 py-0.5 rounded-full text-[11px] font-medium {demo.syncStatus === 'failed'
							? 'bg-rose-100 text-rose-800 dark:bg-rose-500/20 dark:text-rose-200'
							: demo.syncStatus === 'retrying'
								? 'bg-amber-200 text-amber-950 dark:bg-amber-500/30 dark:text-amber-100'
								: demo.syncStatus === 'completed'
									? 'bg-emerald-100 text-emerald-800 dark:bg-emerald-500/20 dark:text-emerald-200'
									: 'bg-sky-100 text-sky-800 dark:bg-sky-500/20 dark:text-sky-200'}"
					>
						{demo.syncMessage}
					</span>
				{/if}
			</div>

			<div class="flex items-center gap-1.5 shrink-0">
				<button
					type="button"
					onclick={() => demo.openDrawer()}
					data-testid="banner-open-simulator-btn"
					data-tip-anchor="budget-demo-simulator"
					class="px-2.5 py-1 rounded-md font-semibold bg-amber-900 text-white hover:bg-amber-800 dark:bg-amber-500 dark:text-slate-950 dark:hover:bg-amber-400 transition-colors"
				>
					Open Simulator
				</button>
				<button
					type="button"
					disabled={isSyncing}
					onclick={() => void demo.triggerSyncAndPoll()}
					data-testid="banner-sync-now-btn"
					data-tip-anchor="budget-sync"
					class="px-2.5 py-1 rounded-md font-semibold border border-amber-300 dark:border-amber-700 bg-white dark:bg-slate-900 text-amber-900 dark:text-amber-200 hover:bg-amber-100 dark:hover:bg-amber-900/40 disabled:opacity-50 transition-colors"
				>
					{isSyncing ? 'Syncing...' : 'Sync Now'}
				</button>
				<button
					type="button"
					disabled={demo.loading}
					onclick={() => void demo.toggleDemo(false)}
					data-testid="banner-exit-demo-btn"
					class="px-2.5 py-1 rounded-md font-medium text-amber-800 dark:text-amber-300 hover:bg-amber-200/60 dark:hover:bg-amber-800/40 transition-colors"
				>
					Exit Demo
				</button>
			</div>
		</div>
	{/if}

	{#if syncHealthAlert}
		<div
			data-testid="sync-health-banner"
			data-alert-kind={syncHealthAlert.kind}
			class="px-4 sm:px-6 py-2 border-b text-xs shrink-0 {syncHealthAlert.kind === 'error'
				? 'bg-rose-50 dark:bg-rose-950/50 border-rose-200 dark:border-rose-800/70'
				: 'bg-amber-50 dark:bg-amber-950/50 border-amber-200 dark:border-amber-800/70'}"
		>
			<div class="max-w-[1440px] mx-auto w-full flex flex-wrap items-center justify-between gap-2">
				<div class="flex flex-wrap items-center gap-2 min-w-0">
					<span
						class="font-semibold {syncHealthAlert.kind === 'error'
							? 'text-rose-900 dark:text-rose-200'
							: 'text-amber-900 dark:text-amber-200'}"
					>
						{syncHealthAlert.title}:
					</span>
					<span
						class="break-words min-w-0 {syncHealthAlert.kind === 'error'
							? 'text-rose-800 dark:text-rose-200/90'
							: 'text-amber-800 dark:text-amber-200/90'}"
					>
						{syncHealthAlert.detail}
					</span>
				</div>

				<div class="flex items-center gap-1.5 shrink-0">
					{#if syncHealthAlert.showSyncNow && workspace.canEdit}
						<button
							type="button"
							disabled={isSyncing}
							onclick={() => void demo.triggerSyncAndPoll()}
							data-testid="sync-health-sync-now-btn"
							class="px-2.5 py-1 rounded-md font-semibold disabled:opacity-50 transition-colors {syncHealthAlert.kind === 'error'
								? 'bg-rose-600 hover:bg-rose-500 text-white'
								: 'bg-amber-700 hover:bg-amber-600 text-white'}"
						>
							{isSyncing ? 'Syncing...' : 'Sync Now'}
						</button>
					{/if}
					<a
						href="/settings#bank"
						data-testid="sync-health-settings-link"
						class="px-2.5 py-1 rounded-md font-medium border transition-colors {syncHealthAlert.kind === 'error'
							? 'border-rose-300 dark:border-rose-700 text-rose-900 dark:text-rose-200 hover:bg-rose-100 dark:hover:bg-rose-900/40'
							: 'border-amber-300 dark:border-amber-700 text-amber-900 dark:text-amber-200 hover:bg-amber-100 dark:hover:bg-amber-900/40'}"
					>
						Bank Settings
					</a>
					<button
						type="button"
						aria-label="Dismiss bank sync alert"
						data-testid="sync-health-dismiss-btn"
						onclick={() => (dismissedSyncAlertKey = syncHealthAlert.key)}
						class="px-2 py-1 rounded-md font-medium transition-colors {syncHealthAlert.kind === 'error'
							? 'text-rose-700 dark:text-rose-300 hover:bg-rose-200/60 dark:hover:bg-rose-800/40'
							: 'text-amber-800 dark:text-amber-300 hover:bg-amber-200/60 dark:hover:bg-amber-800/40'}"
					>
						Dismiss
					</button>
				</div>
			</div>
		</div>
	{/if}

	{#if auth.isAuthenticated}
		<InstallPromptBanner />
	{/if}

	<main class="flex-1 overflow-y-auto overscroll-contain-scroll">
		{#if auth.isAuthenticated && auth.accountDisabled}
			<div class="min-h-full flex items-center justify-center p-4">
				<div
					data-testid="account-disabled-card"
					class="w-full max-w-md rounded-2xl border border-status-danger/30 bg-surface p-6 shadow-xl text-center space-y-4"
				>
					<h2 class="text-lg font-bold text-ink-primary">Account Disabled</h2>
					<p class="text-xs text-ink-secondary leading-relaxed">
						Your account has been disabled by a platform administrator. Contact your administrator if you believe this is a mistake.
					</p>
					<button
						type="button"
						onclick={() => {
							demo.resetOnLogout();
							tips.resetOnLogout();
							workspace.resetOnLogout();
							void auth.logout();
						}}
						class="px-4 py-2 rounded-lg bg-accent-primary text-accent-primary-text text-xs font-semibold hover:opacity-90"
					>
						Sign Out
					</button>
				</div>
			</div>
		{:else}
			{@render children()}
		{/if}
	</main>

	{#if showMobileNav}
		<nav
			aria-label="Mobile navigation"
			data-testid="mobile-bottom-nav"
			style="padding-bottom: env(safe-area-inset-bottom, 0px);"
			class="md:hidden shrink-0 grid grid-cols-5 border-t border-border bg-surface/95 backdrop-blur-sm select-none z-30"
		>
			<a
				href="/budget"
				aria-current={isBudgetActive ? 'page' : undefined}
				class="flex flex-col items-center justify-center gap-0.5 py-2 min-h-[52px] text-[11px] sm:text-xs font-semibold transition-colors {isBudgetActive
					? 'text-accent-pop'
					: 'text-ink-secondary hover:text-ink-primary'}"
			>
				<svg class="w-5 h-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
					<rect x="3" y="4" width="18" height="16" rx="2" />
					<path d="M3 10h18" />
					<path d="M9 15h6" />
				</svg>
				<span>Budget</span>
			</a>
			<a
				href="/insights"
				data-testid="mobile-insights-nav-link"
				aria-current={isInsightsActive ? 'page' : undefined}
				class="flex flex-col items-center justify-center gap-0.5 py-2 min-h-[52px] text-[11px] sm:text-xs font-semibold transition-colors {isInsightsActive
					? 'text-accent-pop'
					: 'text-ink-secondary hover:text-ink-primary'}"
			>
				<svg class="w-5 h-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
					<path d="M3 3v18h18" />
					<path d="m19 9-5 5-4-4-3 3" />
				</svg>
				<span>Insights</span>
			</a>
			<a
				href="/accounts"
				aria-current={isAccountsActive ? 'page' : undefined}
				class="flex flex-col items-center justify-center gap-0.5 py-2 min-h-[52px] text-[11px] sm:text-xs font-semibold transition-colors {isAccountsActive
					? 'text-accent-pop'
					: 'text-ink-secondary hover:text-ink-primary'}"
			>
				<svg class="w-5 h-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
					<path d="M3 21h18" />
					<path d="M3 10h18" />
					<path d="M5 6l7-3 7 3" />
					<path d="M4 10v11M20 10v11M8 14v3M12 14v3M16 14v3" />
				</svg>
				<span>Accounts</span>
			</a>
			<a
				href="/rules"
				aria-current={isRulesActive ? 'page' : undefined}
				class="relative flex flex-col items-center justify-center gap-0.5 py-2 min-h-[52px] text-[11px] sm:text-xs font-semibold transition-colors {isRulesActive
					? 'text-accent-pop'
					: 'text-ink-secondary hover:text-ink-primary'}"
			>
				<div class="relative">
					<svg class="w-5 h-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
						<path d="M4 21v-7M4 10V3M12 21v-9M12 8V3M20 21v-5M20 12V3M1 14h6M9 8h6M17 16h6" />
					</svg>
					{#if navBadges.orphanedRulesCount > 0}
						<span class="absolute -top-1 -right-2.5 inline-flex items-center justify-center min-w-[16px] h-4 px-1 rounded-full text-[10px] font-bold bg-amber-500 text-white">
							{navBadges.orphanedRulesCount}
						</span>
					{/if}
				</div>
				<span>Rules</span>
			</a>
			<a
				href="/receipts"
				aria-current={isReceiptsActive ? 'page' : undefined}
				class="relative flex flex-col items-center justify-center gap-0.5 py-2 min-h-[52px] text-[11px] sm:text-xs font-semibold transition-colors {isReceiptsActive
					? 'text-accent-pop'
					: 'text-ink-secondary hover:text-ink-primary'}"
			>
				<div class="relative">
					<svg class="w-5 h-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
						<path d="M4 2v20l2-1 2 1 2-1 2 1 2-1 2 1 2-1 2 1V2l-2 1-2-1-2 1-2-1-2 1-2-1-2 1Z" />
						<path d="M8 7h8M8 11h8M8 15h5" />
					</svg>
					{#if navBadges.unreviewedReceiptsCount > 0}
						<span class="absolute -top-1 -right-2.5 inline-flex items-center justify-center min-w-[16px] h-4 px-1 rounded-full text-[10px] font-bold bg-accent-pop text-white">
							{navBadges.unreviewedReceiptsCount}
						</span>
					{/if}
				</div>
				<span>Receipts</span>
			</a>
		</nav>
	{/if}

	{#if auth.isAuthenticated && demo.isDemo}
		<DemoSimulatorDrawer />
	{/if}

	<PushPromptModal
		open={pushModalOpen}
		vapidPublicKey={pushConfig?.vapid_public_key ?? ''}
		serverEnabled={pushConfig?.enabled ?? false}
		environment={pushEnv}
		onClose={() => (pushModalOpen = false)}
		onDismiss={() => dismissPushPrompt()}
		onSubscribed={() => {
			dismissPushPrompt();
		}}
	/>

	{#if auth.isAuthenticated && !auth.accountDisabled && !isPublicPath && !isAdminActive}
		<Coachmark
			pathname={currentPath}
			isDemo={demo.isDemo}
			paused={pushModalOpen || demo.drawerOpen}
		/>
	{/if}
</div>
{/if}

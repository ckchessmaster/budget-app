<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import {
		fetchBalanceSheet,
		fetchDebtPaydown,
		fetchDriftAndMerchants,
		fetchInsightsPulse
	} from '$lib/api/insights';
	import BalanceSheetSection from '$lib/components/insights/BalanceSheetSection.svelte';
	import ConfigureEssentialsModal from '$lib/components/insights/ConfigureEssentialsModal.svelte';
	import DebtPaydownSection from '$lib/components/insights/DebtPaydownSection.svelte';
	import KpiPulseGrid from '$lib/components/insights/KpiPulseGrid.svelte';
	import ManualBalanceItemModal, {
		type EditableManualItem
	} from '$lib/components/insights/ManualBalanceItemModal.svelte';
	import NetWorthTrajectoryChart from '$lib/components/insights/NetWorthTrajectoryChart.svelte';
	import PlanDriftSection from '$lib/components/insights/PlanDriftSection.svelte';
	import TimeframeFilterBar from '$lib/components/insights/TimeframeFilterBar.svelte';
	import TopMerchantsSection from '$lib/components/insights/TopMerchantsSection.svelte';
	import { auth } from '$lib/stores/auth.svelte';
	import { demo } from '$lib/stores/demo.svelte';
	import { workspace } from '$lib/stores/workspace.svelte';
	import type {
		BalanceSheetResponse,
		DebtPaydownResponse,
		DriftAndMerchantsResponse,
		InsightsPulse,
		TimeframePreset
	} from '$lib/types/insights';

	let preset = $state<TimeframePreset>('YTD');
	let customStart = $state('');
	let customEnd = $state('');

	let pulse = $state<InsightsPulse | null>(null);
	let balanceSheet = $state<BalanceSheetResponse | null>(null);
	let debtPaydown = $state<DebtPaydownResponse | null>(null);
	let driftAndMerchants = $state<DriftAndMerchantsResponse | null>(null);
	let loading = $state(true);
	let errorMsg = $state('');
	let essentialsModalOpen = $state(false);
	let manualModalOpen = $state(false);
	let editingManualItem = $state<EditableManualItem | null>(null);
	let requestSeq = 0;

	async function loadInsights(
		nextPreset: TimeframePreset = preset,
		startDate = customStart,
		endDate = customEnd
	) {
		const seq = ++requestSeq;
		loading = true;
		errorMsg = '';
		const params = {
			preset: nextPreset,
			startDate: nextPreset === 'CUSTOM' ? startDate : undefined,
			endDate: nextPreset === 'CUSTOM' ? endDate : undefined
		};
		try {
			const [pulseRes, bsRes, dpRes, dmRes] = await Promise.all([
				fetchInsightsPulse(params),
				fetchBalanceSheet(params),
				fetchDebtPaydown(params),
				fetchDriftAndMerchants(params)
			]);
			if (seq !== requestSeq) return;
			pulse = pulseRes;
			balanceSheet = bsRes;
			debtPaydown = dpRes;
			driftAndMerchants = dmRes;
			preset = pulseRes.timeframe.preset;
			if (pulseRes.timeframe.preset === 'CUSTOM') {
				customStart = pulseRes.timeframe.startDate;
				customEnd = pulseRes.timeframe.endDate;
			}
		} catch (err: any) {
			if (seq !== requestSeq) return;
			errorMsg = err?.message || 'Failed to load financial insights.';
		} finally {
			if (seq === requestSeq) {
				loading = false;
			}
		}
	}

	function handleSelectPreset(nextPreset: Exclude<TimeframePreset, 'CUSTOM'>) {
		preset = nextPreset;
		void loadInsights(nextPreset);
	}

	function handleApplyCustom(startDate: string, endDate: string) {
		preset = 'CUSTOM';
		customStart = startDate;
		customEnd = endDate;
		void loadInsights('CUSTOM', startDate, endDate);
	}

	function openAddManualItem() {
		editingManualItem = null;
		manualModalOpen = true;
	}

	function openEditManualItem(target: EditableManualItem) {
		editingManualItem = target;
		manualModalOpen = true;
	}

	let lastKey = $state('');
	$effect(() => {
		const key = `${demo.dataVersion}:${workspace.activeWorkspaceId}`;
		if (key !== lastKey && auth.isAuthenticated) {
			const hadPrior = lastKey !== '';
			lastKey = key;
			if (hadPrior) {
				void loadInsights();
			}
		}
	});

	onMount(async () => {
		await auth.ready();
		if (!auth.isAuthenticated && !auth.canAccessOffline) {
			void goto('/login');
			return;
		}
		await loadInsights();
	});

	let presetLabel = $derived(
		pulse?.timeframe.preset === 'CUSTOM' ? 'Custom' : (pulse?.timeframe.preset ?? preset)
	);
</script>

<svelte:head>
	<title>Insights · Kingdon Finance</title>
</svelte:head>

<div class="min-h-full flex flex-col">
	<TimeframeFilterBar
		{preset}
		activeWindow={pulse?.timeframe ?? null}
		{loading}
		onSelectPreset={handleSelectPreset}
		onApplyCustom={handleApplyCustom}
	/>

	<div class="max-w-[1440px] w-full mx-auto px-4 sm:px-6 py-5 sm:py-6 space-y-6">
		{#if errorMsg}
			<div
				data-testid="insights-error-banner"
				class="rounded-2xl border border-status-danger/30 bg-status-danger-bg px-4 py-3 text-xs text-status-danger flex items-center justify-between gap-3"
			>
				<span>{errorMsg}</span>
				<button
					type="button"
					onclick={() => void loadInsights()}
					class="font-semibold underline hover:opacity-80"
				>
					Retry
				</button>
			</div>
		{/if}

		{#if !pulse && loading}
			<div
				data-testid="insights-loading-skeleton"
				class="grid grid-cols-2 lg:grid-cols-3 xl:grid-cols-5 gap-3 sm:gap-4"
			>
				{#each [0, 1, 2, 3, 4] as idx (idx)}
					<div
						class="{idx === 0 ? 'col-span-2 sm:col-span-1' : idx === 4 ? 'col-span-2 lg:col-span-2 xl:col-span-1' : ''} h-36 rounded-2xl border border-border bg-surface p-5 animate-pulse space-y-3"
					>
						<div class="h-3 w-24 rounded bg-subtle"></div>
						<div class="h-7 w-32 rounded bg-subtle"></div>
						<div class="h-3 w-40 rounded bg-subtle"></div>
					</div>
				{/each}
			</div>
		{:else if pulse}
			<KpiPulseGrid
				{pulse}
				canEdit={workspace.canEdit}
				onOpenConfigureEssentials={() => (essentialsModalOpen = true)}
			/>

			{#if pulse.accountCount === 0 && pulse.manualItemCount === 0}
				<div
					data-testid="insights-no-accounts-callout"
					class="rounded-2xl border border-border bg-surface p-5 flex flex-wrap items-center justify-between gap-3"
				>
					<div class="space-y-1">
						<h3 class="text-sm font-semibold text-ink-primary">Connect or add accounts to populate your balance sheet</h3>
						<p class="text-xs text-ink-secondary">
							Add checking, savings, investment, credit card, or loan accounts—or add manual property &amp; vehicles below—to track Net Worth and Runway automatically.
						</p>
					</div>
					<a
						href="/accounts"
						class="px-3.5 py-2 rounded-lg bg-accent-primary text-accent-primary-text text-xs font-semibold hover:opacity-90 transition-opacity"
					>
						Manage Accounts
					</a>
				</div>
			{/if}

			{#if balanceSheet}
				<NetWorthTrajectoryChart
					points={balanceSheet.trajectory}
					{presetLabel}
				/>

				<BalanceSheetSection
					{balanceSheet}
					canEdit={workspace.canEdit}
					onAddManualItem={openAddManualItem}
					onEditManualItem={openEditManualItem}
					onUpdated={() => loadInsights()}
				/>
			{/if}

			{#if debtPaydown}
				<DebtPaydownSection {debtPaydown} {presetLabel} />
			{/if}

			{#if driftAndMerchants}
				<PlanDriftSection planDrift={driftAndMerchants.planDrift} />
				<TopMerchantsSection merchantSpend={driftAndMerchants.merchantSpend} />
			{/if}
		{/if}
	</div>
</div>

{#if pulse}
	<ConfigureEssentialsModal
		isOpen={essentialsModalOpen}
		categories={pulse.essentialCategories}
		onClose={() => (essentialsModalOpen = false)}
		onSaved={() => loadInsights()}
	/>
{/if}

{#if balanceSheet}
	<ManualBalanceItemModal
		isOpen={manualModalOpen}
		editing={editingManualItem}
		availableLoans={balanceSheet.availableLoans}
		onClose={() => (manualModalOpen = false)}
		onSaved={() => loadInsights()}
	/>
{/if}

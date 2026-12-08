<script lang="ts">
	import { dismissPendingAlerts, fetchPendingAlerts } from '$lib/api/transactions';
	import type { PendingAlertItem } from '$lib/types/transaction';

	interface Props {
		// Invoked by the "Review Dropped" call to action. The Budget page uses it to open the
		// transactions panel and activate the dropped filter.
		onReviewDropped?: () => void;
	}

	let { onReviewDropped }: Props = $props();

	let alerts = $state<PendingAlertItem[]>([]);
	let loaded = $state(false);
	let dismissing = $state(false);
	let dismissingId = $state<string | null>(null);
	let errorMessage = $state('');
	let showPrunedDetails = $state(false);

	let droppedAlerts = $derived(
		alerts.filter((a) => a.kind === 'DROPPED')
	);
	let prunedAlerts = $derived(alerts.filter((a) => a.kind === 'PRUNED'));
	let hasAlerts = $derived(alerts.length > 0);

	let droppedSummary = $derived.by(() => {
		const n = droppedAlerts.length;
		if (n === 0) return '';
		return `${n} dropped pending ${n === 1 ? 'transaction' : 'transactions'} ${
			n === 1 ? 'is' : 'are'
		} no longer reported by your bank and ${n === 1 ? 'has' : 'have'} not merged into a posted charge.`;
	});
	let prunedSummary = $derived.by(() => {
		const n = prunedAlerts.length;
		if (n === 0) return '';
		return `${n} unmerged pending ${
			n === 1 ? 'transaction was' : 'transactions were'
		} automatically removed during sync.`;
	});

	async function load() {
		try {
			alerts = await fetchPendingAlerts();
		} catch {
			// The banner is informational; a failed fetch should not break the Budget page.
			alerts = [];
		} finally {
			loaded = true;
		}
	}

	$effect(() => {
		void load();
	});

	function formatAmount(amount: number): string {
		const abs = Math.abs(amount).toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		});
		return amount < 0 ? `-$${abs}` : `$${abs}`;
	}

	function formatDate(iso: string): string {
		if (!iso) return '';
		const [y, m, d] = iso.slice(0, 10).split('-').map(Number);
		if (!y || !m || !d) return iso;
		return new Date(Date.UTC(y, m - 1, d)).toLocaleDateString('en-US', {
			month: 'short',
			day: 'numeric',
			timeZone: 'UTC'
		});
	}

	function handleReviewDropped() {
		onReviewDropped?.();
	}

	async function dismissOne(id: string) {
		if (dismissingId) return;
		dismissingId = id;
		errorMessage = '';
		try {
			await dismissPendingAlerts({ id });
			alerts = alerts.filter((a) => a.id !== id);
		} catch (err: any) {
			errorMessage = err?.message || 'Failed to dismiss alert.';
		} finally {
			dismissingId = null;
		}
	}

	async function dismissAll() {
		if (dismissing) return;
		dismissing = true;
		errorMessage = '';
		try {
			await dismissPendingAlerts({ dismissAll: true });
			alerts = [];
		} catch (err: any) {
			errorMessage = err?.message || 'Failed to dismiss alerts.';
		} finally {
			dismissing = false;
		}
	}
</script>

{#if loaded && hasAlerts}
	<div
		data-testid="pending-alerts-banner"
		role="status"
		class="rounded-2xl border border-status-warn/40 bg-status-warn-bg px-4 py-3 space-y-2.5"
	>
		<div class="flex items-start justify-between gap-3">
			<div class="flex items-start gap-2.5">
				<svg
					class="w-4 h-4 text-status-warn mt-0.5 shrink-0"
					viewBox="0 0 24 24"
					fill="none"
					stroke="currentColor"
					stroke-width="2"
					aria-hidden="true"
				>
					<path d="M10.29 3.86 1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0z" />
					<line x1="12" y1="9" x2="12" y2="13" />
					<line x1="12" y1="17" x2="12.01" y2="17" />
				</svg>
				<div class="space-y-1">
					<p class="text-xs font-semibold text-status-warn">Pending transactions need review</p>

					{#if droppedAlerts.length > 0}
						<p data-testid="pending-alerts-dropped-summary" class="text-xs text-ink-secondary">
							{droppedSummary}
						</p>
						{#if onReviewDropped}
							<button
								type="button"
								data-testid="pending-alerts-review-btn"
								onclick={handleReviewDropped}
								class="mt-0.5 rounded-md bg-status-warn text-white px-2.5 py-1 text-[11px] font-semibold hover:opacity-90 transition-opacity"
							>
								Review Dropped
							</button>
						{/if}
					{/if}

					{#if prunedAlerts.length > 0}
						<div class="pt-1">
							<p data-testid="pending-alerts-pruned-summary" class="text-xs text-ink-secondary">
								{prunedSummary}
							</p>
							<button
								type="button"
								data-testid="pending-alerts-pruned-toggle"
								aria-expanded={showPrunedDetails}
								onclick={() => (showPrunedDetails = !showPrunedDetails)}
								class="mt-1 text-[11px] font-semibold text-status-warn hover:underline"
							>
								{showPrunedDetails ? 'Hide details' : 'Show details'}
							</button>

							{#if showPrunedDetails}
								<ul data-testid="pending-alerts-pruned-list" class="mt-1.5 space-y-1">
									{#each prunedAlerts as alert (alert.id)}
										<li
											class="flex items-center justify-between gap-2 rounded-md bg-surface/60 px-2 py-1"
										>
											<span class="text-[11px] text-ink-primary min-w-0 truncate">
												{alert.merchantName}
												<span class="text-ink-muted">
													{formatAmount(alert.amount)} · {formatDate(alert.transactionDate)}
													{alert.accountName ? `· ${alert.accountName}` : ''}
												</span>
											</span>
											<button
												type="button"
												data-testid={`pending-alerts-dismiss-${alert.id}`}
												aria-label={`Dismiss ${alert.merchantName} alert`}
												disabled={dismissingId === alert.id}
												onclick={() => void dismissOne(alert.id)}
												class="shrink-0 rounded px-1.5 py-0.5 text-[11px] font-medium text-ink-secondary hover:text-ink-primary hover:bg-surface-hover disabled:opacity-50"
											>
												{dismissingId === alert.id ? '…' : 'Dismiss'}
											</button>
										</li>
									{/each}
								</ul>
							{/if}
						</div>
					{/if}

					{#if errorMessage}
						<p data-testid="pending-alerts-error" class="text-[11px] text-status-danger">
							{errorMessage}
						</p>
					{/if}
				</div>
			</div>

			<button
				type="button"
				data-testid="pending-alerts-dismiss-all"
				disabled={dismissing}
				onclick={() => void dismissAll()}
				class="shrink-0 rounded-md border border-status-warn/50 px-2.5 py-1 text-[11px] font-semibold text-status-warn hover:bg-surface-hover disabled:opacity-50 transition-colors"
			>
				{dismissing ? 'Dismissing…' : 'Dismiss all'}
			</button>
		</div>
	</div>
{/if}
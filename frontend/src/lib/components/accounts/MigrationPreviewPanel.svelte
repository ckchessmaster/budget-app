<script lang="ts">
	import type { FeedMigrationPreviewResult } from '$lib/api/migration';

	interface Props {
		preview: FeedMigrationPreviewResult | null;
		loading: boolean;
		error: string | null;
		cutoverOverride: string;
		onCutoverChange: (value: string) => void;
		onRerunPreview: () => void;
		onConfirmCommit: () => void;
		onCancel: () => void;
		commitLabel?: string;
		committing?: boolean;
	}

	let {
		preview,
		loading,
		error,
		cutoverOverride,
		onCutoverChange,
		onRerunPreview,
		onConfirmCommit,
		onCancel,
		commitLabel = 'Commit Migration',
		committing = false
	}: Props = $props();

	const actionMeta: Record<string, { label: string; cls: string }> = {
		adopt_posted: {
			label: 'Adopt In-Place',
			cls: 'bg-emerald-500/15 text-emerald-400 border-emerald-500/30'
		},
		settle_pending: {
			label: 'Settle Pending',
			cls: 'bg-sky-500/15 text-sky-400 border-sky-500/30'
		},
		skip_closed_month: {
			label: 'Closed Month Skip',
			cls: 'bg-amber-500/15 text-amber-400 border-amber-500/30'
		},
		insert_new: {
			label: 'New Insert',
			cls: 'bg-subtle text-ink-secondary border-border'
		}
	};

	function providerLabel(p: string): string {
		if (p === 'simplefin') return 'SimpleFIN';
		if (p === 'plaid') return 'Plaid';
		if (p === 'manual') return 'Manual';
		return 'New Account';
	}
</script>

<div data-testid="migration-preview-panel" class="space-y-4">
	<div class="rounded-xl border border-border bg-subtle/70 p-3 flex flex-wrap items-end justify-between gap-3">
		<div class="space-y-1">
			<label for="migration-cutover-input" class="block text-[11px] font-semibold text-ink-secondary">
				Cutover Date Override (optional)
			</label>
			<p class="text-[11px] text-ink-muted">
				Defaults to 7 days before each account's latest posted bank transaction. Posted rows before this date are skipped.
			</p>
			<div class="flex items-center gap-2 pt-0.5">
				<input
					id="migration-cutover-input"
					data-testid="migration-cutover-input"
					type="date"
					value={cutoverOverride}
					disabled={loading || committing}
					onchange={(e) => onCutoverChange((e.currentTarget as HTMLInputElement).value)}
					class="rounded-lg border border-border bg-surface px-2.5 py-1 text-xs text-ink-primary"
				/>
				{#if cutoverOverride}
					<button
						type="button"
						disabled={loading || committing}
						onclick={() => {
							onCutoverChange('');
							onRerunPreview();
						}}
						class="text-[11px] text-accent-pop hover:underline disabled:opacity-40"
					>
						Reset to Auto (-7d)
					</button>
				{/if}
			</div>
		</div>
		<button
			type="button"
			data-testid="migration-rerun-preview-btn"
			disabled={loading || committing}
			onclick={onRerunPreview}
			class="rounded-lg border border-border bg-surface px-3 py-1.5 text-xs font-medium text-ink-primary hover:bg-surface-hover disabled:opacity-40"
		>
			{loading ? 'Previewing...' : 'Refresh Preview'}
		</button>
	</div>

	{#if error}
		<div
			data-testid="migration-preview-error"
			role="alert"
			class="rounded-lg border border-status-danger/40 bg-status-danger-bg px-3.5 py-2.5 text-xs text-status-danger font-medium"
		>
			{error}
		</div>
	{/if}

	{#if loading && !preview}
		<div
			data-testid="migration-preview-loading"
			class="rounded-xl border border-border bg-subtle p-6 text-center text-xs text-ink-secondary flex items-center justify-center gap-2"
		>
			<span class="inline-block w-3.5 h-3.5 border-2 border-border border-t-accent-pop rounded-full animate-spin"></span>
			<span>Fetching live feed & simulating migration without making any changes...</span>
		</div>
	{:else if preview}
		{#if preview.warnings && preview.warnings.length > 0}
			<div class="rounded-lg border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-300 space-y-1">
				{#each preview.warnings as w, idx (idx)}
					<p>{w}</p>
				{/each}
			</div>
		{/if}

		<div class="space-y-3 max-h-[48vh] overflow-y-auto pr-1">
			{#each preview.accounts as acct (acct.source_account_id)}
				<div
					data-testid="migration-preview-account-{acct.source_account_id}"
					class="rounded-xl border border-border bg-subtle p-3.5 space-y-3"
				>
					<div class="flex flex-wrap items-start justify-between gap-2">
						<div>
							<div class="flex items-center gap-2 flex-wrap">
								<span class="text-xs font-semibold text-ink-primary">
									{acct.source_name}
								</span>
								<span class="text-[11px] text-ink-muted">→</span>
								<span class="text-xs font-medium text-accent-pop">
									{acct.budget_account_name || 'New Budget Account'}
								</span>
								<span class="rounded-full border border-border bg-surface px-2 py-0.5 text-[10px] font-medium text-ink-secondary">
									{acct.current_provider === 'new'
										? 'Create New'
										: acct.current_provider === 'manual'
											? 'Manual Account'
											: `Replacing ${providerLabel(acct.current_provider)}`}
								</span>
							</div>
							{#if acct.effective_cutover_date}
								<p class="text-[11px] text-ink-secondary mt-1">
									Effective cutover: <span class="font-mono text-ink-primary">{acct.effective_cutover_date}</span>
									{#if acct.latest_posted_date}
										<span class="text-ink-muted">(latest posted: {acct.latest_posted_date})</span>
									{/if}
								</p>
							{/if}
						</div>

						{#if acct.provider_balance != null}
							<div class="text-right text-[11px] font-mono">
								<div class="text-ink-primary">Provider: ${acct.provider_balance}</div>
								{#if acct.app_balance != null}
									<div class="text-ink-secondary">App: ${acct.app_balance}</div>
								{/if}
								{#if acct.balance_differs && acct.balance_delta != null}
									<div class="text-amber-400">Delta: ${acct.balance_delta}</div>
								{/if}
							</div>
						{/if}
					</div>

					<div class="grid grid-cols-2 sm:grid-cols-5 gap-2 text-center">
						<div class="rounded-lg border border-border bg-surface px-2 py-1.5">
							<div class="text-sm font-bold font-mono text-ink-primary">{acct.skipped_historical_count}</div>
							<div class="text-[10px] text-ink-muted">Skipped Historical</div>
						</div>
						<div class="rounded-lg border border-emerald-500/30 bg-emerald-500/10 px-2 py-1.5">
							<div class="text-sm font-bold font-mono text-emerald-400">{acct.adopted_in_place_count}</div>
							<div class="text-[10px] text-emerald-300/90">Adopted In-Place</div>
						</div>
						<div class="rounded-lg border border-sky-500/30 bg-sky-500/10 px-2 py-1.5">
							<div class="text-sm font-bold font-mono text-sky-400">{acct.settled_pending_count}</div>
							<div class="text-[10px] text-sky-300/90">Settled Pending</div>
						</div>
						<div class="rounded-lg border border-border bg-surface px-2 py-1.5">
							<div class="text-sm font-bold font-mono text-ink-primary">{acct.new_insert_count}</div>
							<div class="text-[10px] text-ink-muted">New Inserts</div>
						</div>
						<div
							class="rounded-lg border px-2 py-1.5 {acct.unmatched_old_pending.length > 0
								? 'border-amber-500/40 bg-amber-500/10'
								: 'border-border bg-surface'}"
						>
							<div
								class="text-sm font-bold font-mono {acct.unmatched_old_pending.length > 0
									? 'text-amber-400'
									: 'text-ink-primary'}"
							>
								{acct.unmatched_old_pending.length}
							</div>
							<div class="text-[10px] text-ink-muted">Unmatched Pending</div>
						</div>
					</div>

					{#if acct.skipped_closed_month_count > 0}
						<p class="text-[11px] text-amber-400">
							{acct.skipped_closed_month_count} overlapping or historical transaction(s) fall in a closed budget month and will be left untouched.
						</p>
					{/if}

					{#if acct.warnings && acct.warnings.length > 0}
						<div class="text-[11px] text-amber-300 space-y-0.5">
							{#each acct.warnings as w, idx (idx)}
								<p>• {w}</p>
							{/each}
						</div>
					{/if}

					{#if acct.unmatched_old_pending.length > 0}
						<details class="rounded-lg border border-amber-500/30 bg-amber-500/5 px-3 py-2" open>
							<summary class="text-[11px] font-semibold text-amber-300 cursor-pointer">
								{acct.unmatched_old_pending.length} existing pending transaction(s) have no match in the incoming feed
							</summary>
							<p class="text-[11px] text-ink-secondary mt-1">
								These rows will not be deleted automatically — they will either settle once posted or can be cleaned up manually.
							</p>
							<div class="mt-2 space-y-1">
								{#each acct.unmatched_old_pending as up (up.id)}
									<div class="flex items-center justify-between text-[11px] font-mono text-ink-primary">
										<span class="truncate pr-2">{up.transaction_date} · {up.merchant}</span>
										<span class="shrink-0">${up.amount}</span>
									</div>
								{/each}
							</div>
						</details>
					{/if}

					{#if acct.samples.length > 0}
						<details class="rounded-lg border border-border bg-surface px-3 py-2">
							<summary class="text-[11px] font-semibold text-ink-secondary cursor-pointer">
								Transaction preview ({acct.samples.length}{acct.fetched_tx_count > acct.samples.length ? ` of ${acct.fetched_tx_count}` : ''})
							</summary>
							<div class="mt-2 space-y-1.5 max-h-48 overflow-y-auto">
								{#each acct.samples as tx, idx (idx)}
									{@const badge = actionMeta[tx.action] ?? actionMeta.insert_new}
									<div class="flex items-center justify-between gap-2 text-[11px] border-b border-border/50 pb-1 last:border-b-0 last:pb-0">
										<div class="min-w-0 flex items-center gap-2">
											<span class="shrink-0 rounded border px-1.5 py-0.5 text-[10px] font-medium {badge.cls}">
												{badge.label}
											</span>
											<span class="font-mono text-ink-muted shrink-0">{tx.transaction_date}</span>
											<span class="truncate text-ink-primary">{tx.merchant}</span>
											{#if tx.matched_merchant}
												<span class="text-ink-muted truncate hidden sm:inline">
													(matches {tx.matched_merchant}{tx.matched_date ? ` · ${tx.matched_date}` : ''})
												</span>
											{/if}
											{#if tx.preserves_work}
												<span class="shrink-0 text-[10px] text-emerald-400">keeps edits</span>
											{/if}
										</div>
										<span class="font-mono text-ink-primary shrink-0">${tx.amount}</span>
									</div>
								{/each}
							</div>
						</details>
					{/if}
				</div>
			{/each}
		</div>
	{/if}

	<div class="flex items-center justify-end gap-2 pt-2">
		<button
			type="button"
			disabled={committing}
			onclick={onCancel}
			data-testid="migration-preview-back-btn"
			class="rounded-lg border border-border px-3 py-2 text-xs font-medium text-ink-secondary hover:bg-surface-hover disabled:opacity-40"
		>
			Back to Mapping
		</button>
		<button
			type="button"
			disabled={loading || committing || !preview}
			onclick={onConfirmCommit}
			data-testid="migration-preview-commit-btn"
			class="rounded-lg bg-accent-primary text-accent-primary-text px-4 py-2 text-xs font-semibold hover:opacity-90 disabled:opacity-40"
		>
			{committing ? 'Committing...' : commitLabel}
		</button>
	</div>
</div>

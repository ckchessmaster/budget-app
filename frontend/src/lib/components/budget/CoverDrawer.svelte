<script lang="ts">
	import { reallocateFunds } from '$lib/api/budget';
	import type {
		MonthDeficitPreview,
		ReallocateLegPayload,
		RolloverMode
	} from '$lib/types/budget';
	import CategorySearchPicker, { type CategoryPickerOption } from './CategorySearchPicker.svelte';

	const LEFT_TO_BUDGET_ID = '__left_to_budget__';
	const SAVINGS_DRAW_ID = '__savings_draw__';

	export interface DonorCategory {
		id: string;
		name: string;
		available: number;
		rolloverMode?: RolloverMode;
		heldInAccountName?: string | null;
	}

	export interface CoverTargetCategory {
		id: string;
		name: string;
		remaining: number;
		originalPlanned?: number;
		rolloverMode?: RolloverMode;
	}

	interface SourceEntry {
		id: string;
		name: string;
		groupName: string;
		available: number;
		sourceType: 'CATEGORY' | 'LEFT_TO_BUDGET' | 'SAVINGS_DRAW';
		isFund: boolean;
		heldInAccountName?: string | null;
		subtitle: string;
	}

	interface TransferRow {
		rowId: string;
		sourceId: string;
		amount: string;
	}

	interface Props {
		isOpen: boolean;
		yearMonth?: string;
		targetCategory?: CoverTargetCategory | null;
		overspentCategory?: CoverTargetCategory | null;
		availableDonors: DonorCategory[];
		readyToAssign?: number;
		unreservedCash?: number;
		deficitPreview?: MonthDeficitPreview | null;
		isDeficitDeferred?: boolean;
		onAddIncome?: () => void;
		onDeferDeficit?: () => Promise<void> | void;
		onClose: () => void;
		onSuccess: () => void;
	}

	let {
		isOpen,
		yearMonth = new Date().toISOString().slice(0, 7) + '-01',
		targetCategory = null,
		overspentCategory = null,
		availableDonors,
		readyToAssign = 0,
		unreservedCash = 0,
		deficitPreview = null,
		isDeficitDeferred = false,
		onAddIncome,
		onDeferDeficit,
		onClose,
		onSuccess
	}: Props = $props();

	let activeTarget = $derived(targetCategory ?? overspentCategory);
	let isCoverMode = $derived(Boolean(activeTarget && activeTarget.remaining < -0.004));
	let deficit = $derived(activeTarget && activeTarget.remaining < 0 ? Math.abs(activeTarget.remaining) : 0);
	let categoryDeficitDetail = $derived(
		activeTarget && deficitPreview?.categoryDetails
			? deficitPreview.categoryDetails.find((d) => d.categoryId === activeTarget.id) ?? null
			: null
	);
	let hasCategoryCCOverspend = $derived((categoryDeficitDetail?.ccDeficit ?? 0) > 0.005);

	function round2(n: number): number {
		return Math.round(n * 100) / 100;
	}

	function fmt(n: number): string {
		const abs = Math.abs(n).toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		});
		return n < 0 ? `-$${abs}` : `$${abs}`;
	}

	let allSources = $derived.by<SourceEntry[]>(() => {
		const list: SourceEntry[] = [];
		if (readyToAssign > 0.005) {
			const avail = round2(readyToAssign);
			list.push({
				id: LEFT_TO_BUDGET_ID,
				name: 'Left to Budget (Unallocated)',
				groupName: 'Unallocated',
				available: avail,
				sourceType: 'LEFT_TO_BUDGET',
				isFund: false,
				subtitle: `$${avail.toFixed(2)} available`
			});
		}

		const monthlyDonors = availableDonors.filter(
			(d) => d.available > 0.005 && (d.rolloverMode ?? 'SWEEP') === 'SWEEP'
		);
		for (const d of monthlyDonors) {
			const avail = round2(d.available);
			list.push({
				id: d.id,
				name: d.name,
				groupName: 'Monthly Categories',
				available: avail,
				sourceType: 'CATEGORY',
				isFund: false,
				subtitle: `$${avail.toFixed(2)} available`
			});
		}

		const fundDonors = availableDonors.filter(
			(d) => d.available > 0.005 && d.rolloverMode !== undefined && d.rolloverMode !== 'SWEEP'
		);
		for (const d of fundDonors) {
			const avail = round2(d.available);
			list.push({
				id: d.id,
				name: d.name,
				groupName: 'Sinking Funds',
				available: avail,
				sourceType: 'CATEGORY',
				isFund: true,
				heldInAccountName: d.heldInAccountName ?? null,
				subtitle: d.heldInAccountName
					? `$${avail.toFixed(2)} available · in ${d.heldInAccountName}`
					: `$${avail.toFixed(2)} available`
			});
		}

		if (unreservedCash > 0.005) {
			const avail = round2(unreservedCash);
			list.push({
				id: SAVINGS_DRAW_ID,
				name: 'Savings / Unreserved Cash',
				groupName: 'Savings / Cash Cushion',
				available: avail,
				sourceType: 'SAVINGS_DRAW',
				isFund: false,
				subtitle: `$${avail.toFixed(2)} unreserved`
			});
		}

		return list;
	});

	let sourceById = $derived.by(() => {
		const map = new Map<string, SourceEntry>();
		for (const s of allSources) {
			map.set(s.id, s);
		}
		return map;
	});

	let totalAvailableAllSources = $derived(
		round2(allSources.reduce((sum, s) => sum + s.available, 0))
	);

	let rows = $state<TransferRow[]>([]);
	let reasonInput = $state('');
	let isSubmitting = $state(false);
	let isDeferring = $state(false);
	let errorMsg = $state('');
	let nextRowSeq = 1;

	function makeRowId(): string {
		nextRowSeq += 1;
		return `row-${nextRowSeq}`;
	}

	let wasOpenForTarget = '';
	$effect(() => {
		const key = isOpen && activeTarget ? `${activeTarget.id}:${deficit.toFixed(2)}` : '';
		if (!isOpen || !activeTarget) {
			wasOpenForTarget = '';
			return;
		}
		if (key !== wasOpenForTarget) {
			wasOpenForTarget = key;
			const first = allSources[0];
			const initialAmt =
				first && deficit > 0.005
					? round2(Math.min(first.available, deficit)).toFixed(2)
					: '';
			rows = first ? [{ rowId: makeRowId(), sourceId: first.id, amount: initialAmt }] : [];
			reasonInput = '';
			errorMsg = '';
		}
	});

	function optionsForRow(rowId: string): CategoryPickerOption[] {
		const usedElsewhere = new Set(
			rows.filter((r) => r.rowId !== rowId && r.sourceId).map((r) => r.sourceId)
		);
		return allSources
			.filter((s) => !usedElsewhere.has(s.id))
			.map((s) => ({
				id: s.id,
				name: s.name,
				groupName: s.groupName,
				subtitle: s.subtitle
			}));
	}

	let unusedSourcesCount = $derived.by(() => {
		const used = new Set(rows.map((r) => r.sourceId).filter(Boolean));
		return allSources.filter((s) => !used.has(s.id)).length;
	});

	let totalSelected = $derived.by(() => {
		let sum = 0;
		for (const row of rows) {
			const val = Number(row.amount);
			if (Number.isFinite(val) && val > 0) {
				sum += val;
			}
		}
		return round2(sum);
	});

	let remainingToCover = $derived(round2(Math.max(0, deficit - totalSelected)));
	let extraBuffer = $derived(isCoverMode ? round2(Math.max(0, totalSelected - deficit)) : 0);
	let trueShortfallForTarget = $derived(
		isCoverMode ? round2(Math.max(0, deficit - totalAvailableAllSources)) : 0
	);
	let hasAnyRowError = $derived.by(() => {
		for (const row of rows) {
			const src = sourceById.get(row.sourceId);
			if (!src) continue;
			const val = Number(row.amount);
			if (Number.isFinite(val) && val > src.available + 0.001) {
				return true;
			}
		}
		return false;
	});
	let hasValidPositiveLeg = $derived.by(() =>
		rows.some((r) => {
			const src = sourceById.get(r.sourceId);
			const val = Number(r.amount);
			return Boolean(src && Number.isFinite(val) && val > 0 && val <= src.available + 0.001);
		})
	);

	function handleSourceChange(rowId: string, nextSourceId: string) {
		const src = sourceById.get(nextSourceId);
		rows = rows.map((r) => {
			if (r.rowId !== rowId) return r;
			const currentVal = Number(r.amount);
			if (src && Number.isFinite(currentVal) && currentVal > src.available) {
				return { ...r, sourceId: nextSourceId, amount: src.available.toFixed(2) };
			}
			return { ...r, sourceId: nextSourceId };
		});
	}

	function fillRow(rowId: string) {
		const row = rows.find((r) => r.rowId === rowId);
		if (!row) return;
		const src = sourceById.get(row.sourceId);
		if (!src) return;

		let otherSum = 0;
		for (const r of rows) {
			if (r.rowId !== rowId) {
				const v = Number(r.amount);
				if (Number.isFinite(v) && v > 0) otherSum += v;
			}
		}
		const needed = Math.max(0, deficit - otherSum);
		const targetAmt =
			isCoverMode && needed > 0.005 ? Math.min(src.available, needed) : src.available;
		rows = rows.map((r) =>
			r.rowId === rowId ? { ...r, amount: round2(targetAmt).toFixed(2) } : r
		);
	}

	function addSourceRow() {
		const used = new Set(rows.map((r) => r.sourceId).filter(Boolean));
		const nextSrc = allSources.find((s) => !used.has(s.id));
		if (!nextSrc) return;
		const needed = Math.max(0, deficit - totalSelected);
		const suggested =
			isCoverMode && needed > 0.005
				? round2(Math.min(nextSrc.available, needed)).toFixed(2)
				: '';
		rows = [...rows, { rowId: makeRowId(), sourceId: nextSrc.id, amount: suggested }];
	}

	function removeRow(rowId: string) {
		if (rows.length <= 1) return;
		rows = rows.filter((r) => r.rowId !== rowId);
	}

	async function handleSubmit(e: SubmitEvent) {
		e.preventDefault();
		if (!activeTarget || rows.length === 0) return;

		const legs: ReallocateLegPayload[] = [];
		const seenSources = new Set<string>();

		for (const row of rows) {
			const src = sourceById.get(row.sourceId);
			if (!src) {
				errorMsg = 'Please choose a valid source for every row.';
				return;
			}
			if (seenSources.has(src.id)) {
				errorMsg = `Duplicate source selected: ${src.name}.`;
				return;
			}
			seenSources.add(src.id);

			const parsed = round2(Number(row.amount));
			if (!Number.isFinite(parsed) || parsed <= 0) {
				errorMsg = 'Each row must have an amount greater than $0.00.';
				return;
			}
			if (parsed > src.available + 0.001) {
				errorMsg = `${src.name} only has ${fmt(src.available)} available.`;
				return;
			}

			legs.push({
				source_type: src.sourceType,
				...(src.sourceType === 'CATEGORY' ? { from_category_id: src.id } : {}),
				amount: parsed
			});
		}

		if (legs.length === 0) {
			errorMsg = 'Please enter at least one transfer amount.';
			return;
		}

		isSubmitting = true;
		errorMsg = '';
		try {
			await reallocateFunds({
				year_month: yearMonth,
				to_category_id: activeTarget.id,
				reason:
					reasonInput.trim() ||
					(isCoverMode
						? `Cover ${activeTarget.name} overspend`
						: `Move funds to ${activeTarget.name}`),
				transfers: legs
			});
			onSuccess();
		} catch (err: any) {
			errorMsg = err?.message || 'Failed to transfer funds.';
		} finally {
			isSubmitting = false;
		}
	}

	async function handleDefer() {
		if (!onDeferDeficit || isDeferring) return;
		isDeferring = true;
		errorMsg = '';
		try {
			await onDeferDeficit();
			onClose();
		} catch (err: any) {
			errorMsg = err?.message || 'Failed to defer shortfall.';
		} finally {
			isDeferring = false;
		}
	}

	function handleKeydown(e: KeyboardEvent) {
		if (isOpen && activeTarget && e.key === 'Escape' && !isSubmitting && !isDeferring) {
			e.preventDefault();
			onClose();
		}
	}
</script>

<svelte:window onkeydown={handleKeydown} />

{#if isOpen && activeTarget}
	<div class="fixed inset-0 z-50 flex items-end sm:items-stretch sm:justify-end">
		<button
			type="button"
			aria-label="Close cover drawer"
			onclick={onClose}
			class="fixed inset-0 bg-black/50 backdrop-blur-xs transition-opacity"
		></button>

		<div
			role="dialog"
			aria-modal="true"
			aria-labelledby="cover-drawer-title"
			class="relative z-10 w-full sm:max-w-lg bg-surface text-ink-primary border-t sm:border-t-0 sm:border-l border-border rounded-t-2xl sm:rounded-none sm:rounded-l-2xl p-6 shadow-2xl flex flex-col justify-between max-h-[90dvh] sm:max-h-full overflow-y-auto"
		>
			<div>
				<div class="flex items-center justify-between border-b border-border pb-4">
					<div>
						<h2 id="cover-drawer-title" class="text-lg font-semibold text-ink-primary">
							{isCoverMode ? 'Cover Overspending' : 'Move Money'}
						</h2>
						<p class="text-xs text-ink-secondary mt-0.5">
							Move funds into
							<span class="{isCoverMode ? 'text-status-danger' : 'text-accent-pop'} font-medium">
								{activeTarget.name}
							</span>
						</p>
					</div>
					<button
						type="button"
						onclick={onClose}
						aria-label="Close drawer"
						class="rounded-lg p-1.5 text-ink-muted hover:bg-surface-hover hover:text-ink-primary transition-colors"
					>
						✕
					</button>
				</div>

				<!-- Live Progress Summary -->
				<div
					data-testid="cover-progress-summary"
					class="mt-4 rounded-xl border border-border bg-subtle/70 p-3 text-xs space-y-1.5"
				>
					{#if isCoverMode}
						<div class="flex items-center justify-between">
							<span class="text-ink-secondary">Category Deficit</span>
							<span class="font-mono font-semibold text-status-danger">-{fmt(deficit)}</span>
						</div>
						<div class="flex items-center justify-between">
							<span class="text-ink-secondary">Selected to Move</span>
							<span class="font-mono font-semibold text-ink-primary">+{fmt(totalSelected)}</span>
						</div>
						<div class="border-t border-border pt-1.5 flex items-center justify-between">
							{#if remainingToCover > 0.005}
								<span class="font-medium text-ink-primary">Still Uncovered</span>
								<span class="font-mono font-bold text-status-warn">-{fmt(remainingToCover)}</span>
							{:else if extraBuffer > 0.005}
								<span class="font-medium text-ink-primary">New Remaining (Buffer)</span>
								<span class="font-mono font-bold text-status-good">+{fmt(extraBuffer)}</span>
							{:else}
								<span class="font-medium text-status-good">Status</span>
								<span class="font-mono font-bold text-status-good">Fully Covered ($0.00)</span>
							{/if}
						</div>
						{#if categoryDeficitDetail}
							<p
								data-testid="cover-category-deficit-split"
								class="text-[11px] text-ink-secondary pt-0.5"
							>
								If left uncovered: {fmt(categoryDeficitDetail.cashDeficit)} cash · {fmt(categoryDeficitDetail.ccDeficit)} credit card
							</p>
						{/if}
					{:else}
						<div class="flex items-center justify-between">
							<span class="text-ink-secondary">Current Remaining</span>
							<span class="font-mono font-semibold text-ink-primary">{fmt(activeTarget.remaining)}</span>
						</div>
						<div class="flex items-center justify-between">
							<span class="text-ink-secondary">New Remaining</span>
							<span class="font-mono font-bold text-status-good">
								{fmt(round2(activeTarget.remaining + totalSelected))}
							</span>
						</div>
					{/if}
				</div>

				<form onsubmit={handleSubmit} class="mt-4 space-y-4">
					{#if allSources.length === 0}
						<div
							data-testid="no-sources-callout"
							class="rounded-xl border border-status-warn/30 bg-status-warn-bg p-3.5 text-xs text-status-warn space-y-2"
						>
							<p class="font-semibold">
								No Left to Budget, category surpluses, or unreserved cash available to move.
							</p>
							{#if isCoverMode && deficitPreview}
								<p class="text-[11px] text-ink-secondary leading-relaxed">
									At month-end, uncovered cash deficits ({fmt(deficitPreview.totalCashDeficit)}) reduce next month's Left to Budget, and credit card deficits ({fmt(deficitPreview.totalCCDeficit)}) create a Credit Card Debt Interlock.
								</p>
							{/if}
						</div>
					{:else}
						<div class="space-y-3">
							<div class="flex items-center justify-between">
								<span class="text-xs font-medium text-ink-secondary">Move Money From</span>
								<span class="text-[11px] text-ink-muted font-mono">
									{fmt(totalAvailableAllSources)} total available
								</span>
							</div>

							{#each rows as row, idx (row.rowId)}
								{@const selectedSrc = sourceById.get(row.sourceId)}
								{@const parsedRowAmt = Number(row.amount)}
								{@const exceedsRowAvail = Boolean(
									selectedSrc &&
										Number.isFinite(parsedRowAmt) &&
										parsedRowAmt > selectedSrc.available + 0.001
								)}
								<div
									data-testid="cover-source-row"
									class="rounded-xl border border-border bg-canvas/70 p-3 space-y-2.5"
								>
									<div class="flex items-center justify-between gap-2">
										<span class="text-[11px] font-semibold text-ink-secondary">
											Source {rows.length > 1 ? idx + 1 : ''}
										</span>
										{#if rows.length > 1}
											<button
												type="button"
												data-testid="remove-source-row-btn"
												onclick={() => removeRow(row.rowId)}
												class="text-[11px] text-ink-muted hover:text-status-danger transition-colors"
											>
												Remove
											</button>
										{/if}
									</div>

									<CategorySearchPicker
										id={`donor-select-${row.rowId}`}
										categories={optionsForRow(row.rowId)}
										value={row.sourceId}
										ariaLabel={rows.length === 1 ? 'Move Money From' : `Move Money From Source ${idx + 1}`}
										collapsible={true}
										testIdPrefix={`cover-donor-${idx}`}
										onchange={(nextId) => handleSourceChange(row.rowId, nextId)}
									/>

									{#if selectedSrc?.isFund && selectedSrc.heldInAccountName}
										<p
											data-testid="fund-account-warning"
											class="rounded-lg border border-accent-pop/30 bg-accent-tint px-2.5 py-1.5 text-[11px] text-ink-primary"
										>
											Held in <strong>{selectedSrc.heldInAccountName}</strong> — remember to transfer cash between accounts if needed.
										</p>
									{/if}

									{#if selectedSrc?.sourceType === 'SAVINGS_DRAW'}
										<p class="text-[11px] text-ink-secondary">
											One-time draw from unreserved cash cushion (does not copy to next month).
										</p>
									{/if}

									<div class="flex items-center gap-2">
										<div class="flex-1">
											<label
												for={`cover-amount-${row.rowId}`}
												class="sr-only"
											>
												{rows.length === 1 ? 'Amount ($)' : `Amount ($) for source ${idx + 1}`}
											</label>
											<input
												id={`cover-amount-${row.rowId}`}
												aria-label={rows.length === 1 ? 'Amount ($)' : `Amount ($) for source ${idx + 1}`}
												type="number"
												step="0.01"
												min="0.01"
												max={selectedSrc ? selectedSrc.available.toFixed(2) : undefined}
												bind:value={row.amount}
												placeholder="0.00"
												required
												class="w-full rounded-lg border {exceedsRowAvail
													? 'border-status-danger'
													: 'border-border'} bg-surface px-3 py-1.5 text-sm font-mono text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
											/>
										</div>
										<button
											type="button"
											data-testid="fill-source-btn"
											disabled={!selectedSrc}
											onclick={() => fillRow(row.rowId)}
											class="rounded-lg border border-border bg-subtle px-2.5 py-1.5 text-xs font-semibold text-accent-pop hover:bg-surface-hover disabled:opacity-40 transition-colors shrink-0"
										>
											Fill
										</button>
									</div>

									{#if exceedsRowAvail && selectedSrc}
										<p data-testid="row-cap-error" class="text-[11px] text-status-danger">
											Exceeds {selectedSrc.name}'s available balance ({fmt(selectedSrc.available)}).
										</p>
									{/if}
								</div>
							{/each}

							{#if unusedSourcesCount > 0}
								<button
									type="button"
									data-testid="add-source-row-btn"
									onclick={addSourceRow}
									class="w-full rounded-lg border border-dashed border-border bg-subtle/40 px-3 py-2 text-xs font-semibold text-accent-pop hover:bg-surface-hover transition-colors"
								>
									+ Add another source
								</button>
							{/if}
						</div>

						<div>
							<label for="cover-reason" class="block text-xs font-medium text-ink-secondary mb-1.5">
								Reason (optional)
							</label>
							<input
								id="cover-reason"
								type="text"
								placeholder={isCoverMode ? 'e.g., Extra groceries for guests' : 'e.g., Boost travel buffer'}
								bind:value={reasonInput}
								class="w-full rounded-lg border border-border bg-canvas px-3 py-2 text-sm text-ink-primary placeholder:text-ink-muted focus:border-accent-pop focus:outline-none"
							/>
						</div>
					{/if}

					{#if isCoverMode && (trueShortfallForTarget > 0.005 || (hasCategoryCCOverspend && onDeferDeficit))}
						{@const isTrueShortfall = trueShortfallForTarget > 0.005}
						<div
							data-testid="true-shortfall-panel"
							class="rounded-xl border {isTrueShortfall
								? 'border-status-danger/30 bg-status-danger-bg/60'
								: 'border-status-warn/40 bg-status-warn-bg'} p-3.5 text-xs space-y-2.5"
						>
							<div>
								{#if isTrueShortfall}
									<p class="font-semibold text-status-danger">
										Shortfall of {fmt(trueShortfallForTarget)} beyond all available funds
									</p>
									{#if deficitPreview}
										<p class="text-[11px] text-ink-secondary mt-1 leading-snug">
											Month-end impact if left uncovered: {fmt(deficitPreview.totalCashDeficit)} cash deduction from next month · {fmt(deficitPreview.totalCCDeficit)} credit card debt interlock.
										</p>
									{/if}
								{:else if categoryDeficitDetail}
									<p class="font-semibold text-status-warn">
										{fmt(categoryDeficitDetail.ccDeficit)} of this overspend is on credit card(s)
									</p>
									<p class="text-[11px] text-ink-secondary mt-1 leading-snug">
										You can cover from another category above, or defer to month-end to leave sinking funds untouched and create a Credit Card Debt Interlock.
									</p>
								{/if}
							</div>
							<div class="flex flex-wrap items-center gap-2">
								{#if onAddIncome}
									<button
										type="button"
										data-testid="cover-add-income-btn"
										onclick={() => {
											onClose();
											onAddIncome();
										}}
										class="rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs font-semibold text-ink-primary hover:bg-surface-hover transition-colors"
									>
										+ Add Income
									</button>
								{/if}
								{#if onDeferDeficit && !isDeficitDeferred}
									<button
										type="button"
										data-testid="cover-defer-deficit-btn"
										disabled={isDeferring}
										onclick={() => void handleDefer()}
										class="rounded-lg border {isTrueShortfall
											? 'border-status-danger/40 text-status-danger'
											: 'border-status-warn/40 text-status-warn'} bg-surface px-2.5 py-1.5 text-xs font-semibold hover:bg-surface-hover disabled:opacity-50 transition-colors"
									>
										{isDeferring ? 'Deferring...' : 'Defer Shortfall to Month-End'}
									</button>
								{:else if isDeficitDeferred}
									<span class="text-[11px] text-ink-muted">Deferred to month-end</span>
								{/if}
							</div>
						</div>
					{/if}

					{#if errorMsg}
						<p class="text-xs text-status-danger bg-status-danger-bg border border-status-danger/30 rounded-lg px-3 py-2">
							{errorMsg}
						</p>
					{/if}

					<div class="flex items-center justify-end gap-3 pt-2">
						<button
							type="button"
							onclick={onClose}
							class="rounded-lg border border-border bg-subtle px-4 py-2 text-xs font-medium text-ink-secondary hover:bg-surface-hover hover:text-ink-primary transition-colors"
						>
							Cancel
						</button>
						<button
							type="submit"
							disabled={isSubmitting || allSources.length === 0 || hasAnyRowError || !hasValidPositiveLeg}
							class="rounded-lg bg-accent-primary px-4 py-2 text-xs font-semibold text-accent-primary-text hover:opacity-90 disabled:opacity-50 transition-opacity"
						>
							{#if isSubmitting}
								Transferring...
							{:else if !isCoverMode}
								Move {totalSelected > 0 ? fmt(totalSelected) : 'Funds'}
							{:else if remainingToCover > 0.005 && totalSelected > 0}
								Cover {fmt(totalSelected)} (Partial)
							{:else}
								Cover Overspend
							{/if}
						</button>
					</div>
				</form>
			</div>
		</div>
	</div>
{/if}

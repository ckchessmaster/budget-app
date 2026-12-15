<script lang="ts">
	import type { TimeframePreset, TimeframeWindow } from '$lib/types/insights';

	interface Props {
		preset: TimeframePreset;
		activeWindow?: TimeframeWindow | null;
		loading?: boolean;
		onSelectPreset: (preset: Exclude<TimeframePreset, 'CUSTOM'>) => void;
		onApplyCustom: (startDate: string, endDate: string) => void;
	}

	let {
		preset,
		activeWindow = null,
		loading = false,
		onSelectPreset,
		onApplyCustom
	}: Props = $props();

	const PRESETS: Array<{ value: Exclude<TimeframePreset, 'CUSTOM'>; label: string }> = [
		{ value: 'YTD', label: 'YTD' },
		{ value: '3M', label: '3M' },
		{ value: '6M', label: '6M' },
		{ value: '12M', label: '12M' }
	];

	let customOpen = $state(false);
	let customStart = $state('');
	let customEnd = $state('');
	let validationError = $state('');

	$effect(() => {
		if (preset === 'CUSTOM') {
			customOpen = true;
		}
	});

	$effect(() => {
		if (activeWindow) {
			if (!customStart) customStart = activeWindow.startDate;
			if (!customEnd) customEnd = activeWindow.endDate;
		}
	});

	function formatUtcDate(ymd: string, includeYear: boolean): string {
		if (!ymd) return '';
		const [y, m, d] = ymd.split('-').map(Number);
		if (!y || !m || !d) return ymd;
		return new Date(Date.UTC(y, m - 1, d)).toLocaleDateString('en-US', {
			month: 'short',
			day: 'numeric',
			...(includeYear ? { year: 'numeric' } : {}),
			timeZone: 'UTC'
		});
	}

	let windowLabel = $derived.by(() => {
		if (!activeWindow?.startDate || !activeWindow?.endDate) return '';
		const sameYear = activeWindow.startDate.slice(0, 4) === activeWindow.endDate.slice(0, 4);
		const startFmt = formatUtcDate(activeWindow.startDate, !sameYear);
		const endFmt = formatUtcDate(activeWindow.endDate, true);
		return `${startFmt} – ${endFmt}`;
	});

	function handlePresetClick(value: Exclude<TimeframePreset, 'CUSTOM'>) {
		customOpen = false;
		validationError = '';
		onSelectPreset(value);
	}

	function handleCustomToggle() {
		customOpen = true;
		validationError = '';
		if (activeWindow) {
			customStart = customStart || activeWindow.startDate;
			customEnd = customEnd || activeWindow.endDate;
		}
	}

	function handleCustomSubmit(e: SubmitEvent) {
		e.preventDefault();
		validationError = '';
		if (!customStart || !customEnd) {
			validationError = 'Select both a start and end date.';
			return;
		}
		if (customStart > customEnd) {
			validationError = 'Start date must be on or before end date.';
			return;
		}
		onApplyCustom(customStart, customEnd);
	}
</script>

<div
	data-testid="timeframe-filter-bar"
	class="sticky top-0 z-20 w-full bg-surface/95 backdrop-blur-sm border-b border-border"
>
	<div class="max-w-[1440px] mx-auto px-4 sm:px-6 py-3 flex flex-col gap-2.5">
		<div class="flex flex-wrap items-center justify-between gap-3">
			<div class="flex flex-wrap items-center gap-2.5">
				<h2 class="text-sm font-bold tracking-tight text-ink-primary">Financial Pulse</h2>
				{#if windowLabel}
					<span
						data-testid="active-timeframe-label"
						class="text-xs font-medium text-ink-secondary bg-subtle border border-border rounded-full px-2.5 py-0.5 tabular-nums"
					>
						{windowLabel}
					</span>
				{/if}
				{#if loading}
					<span
						data-testid="timeframe-updating-pill"
						class="text-[11px] font-medium text-accent-pop bg-accent-tint px-2 py-0.5 rounded-full"
					>
						Updating...
					</span>
				{/if}
			</div>

			<div
				role="group"
				aria-label="Global timeframe filter"
				class="inline-flex flex-wrap items-center rounded-xl border border-border bg-subtle p-1 gap-0.5"
			>
				{#each PRESETS as opt (opt.value)}
					{@const isActive = preset === opt.value && !customOpen}
					<button
						type="button"
						data-testid={`timeframe-btn-${opt.value}`}
						aria-pressed={isActive}
						onclick={() => handlePresetClick(opt.value)}
						class="px-3 py-1.5 rounded-lg text-xs font-semibold transition-colors {isActive
							? 'bg-surface text-accent-pop shadow-xs border border-border/80'
							: 'text-ink-secondary hover:text-ink-primary hover:bg-surface-hover'}"
					>
						{opt.label}
					</button>
				{/each}
				<button
					type="button"
					data-testid="timeframe-btn-CUSTOM"
					aria-pressed={preset === 'CUSTOM' || customOpen}
					onclick={handleCustomToggle}
					class="px-3 py-1.5 rounded-lg text-xs font-semibold transition-colors {preset === 'CUSTOM' || customOpen
						? 'bg-surface text-accent-pop shadow-xs border border-border/80'
						: 'text-ink-secondary hover:text-ink-primary hover:bg-surface-hover'}"
				>
					Custom
				</button>
			</div>
		</div>

		{#if customOpen}
			<form
				onsubmit={handleCustomSubmit}
				data-testid="custom-date-range-form"
				class="flex flex-wrap items-end gap-2.5 pt-1 border-t border-border/60"
			>
				<div>
					<label for="insights-start-date" class="block text-[11px] font-medium text-ink-secondary mb-1">
						Start Date
					</label>
					<input
						id="insights-start-date"
						type="date"
						bind:value={customStart}
						class="rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs text-ink-primary focus:border-accent-pop focus:outline-none"
					/>
				</div>
				<div>
					<label for="insights-end-date" class="block text-[11px] font-medium text-ink-secondary mb-1">
						End Date
					</label>
					<input
						id="insights-end-date"
						type="date"
						bind:value={customEnd}
						class="rounded-lg border border-border bg-canvas px-2.5 py-1.5 text-xs text-ink-primary focus:border-accent-pop focus:outline-none"
					/>
				</div>
				<button
					type="submit"
					data-testid="apply-custom-range-btn"
					disabled={loading}
					class="px-3.5 py-1.5 rounded-lg bg-accent-primary text-accent-primary-text text-xs font-semibold hover:opacity-90 disabled:opacity-50 transition-opacity"
				>
					Apply
				</button>
				{#if validationError}
					<p data-testid="custom-range-error" class="text-xs text-status-danger font-medium py-1">
						{validationError}
					</p>
				{/if}
			</form>
		{/if}
	</div>
</div>

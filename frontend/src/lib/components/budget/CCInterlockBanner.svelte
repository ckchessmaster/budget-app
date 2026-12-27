<script lang="ts">
	import type { CCDebtInterlock } from '$lib/types/budget';

	interface Props {
		pendingInterlocks: CCDebtInterlock[];
		readOnly?: boolean;
		onReview: () => void;
	}

	let { pendingInterlocks, readOnly = false, onReview }: Props = $props();

	const totalDeficit = $derived(
		pendingInterlocks.reduce((sum, item) => sum + item.deficitAmount, 0)
	);

	const sourceMonthLabel = $derived.by(() => {
		const months = Array.from(
			new Set(pendingInterlocks.map((i) => i.sourceMonth.slice(0, 7)).filter(Boolean))
		).sort();
		if (months.length === 0) return '';
		const format = (ym: string) => {
			const [y, m] = ym.split('-').map(Number);
			if (!y || !m) return ym;
			return new Date(Date.UTC(y, m - 1, 1)).toLocaleDateString('en-US', {
				month: 'short',
				year: 'numeric',
				timeZone: 'UTC'
			});
		};
		return months.map(format).join(', ');
	});

	function fmt(n: number): string {
		return `$${Math.abs(n).toLocaleString('en-US', {
			minimumFractionDigits: 2,
			maximumFractionDigits: 2
		})}`;
	}
</script>

{#if pendingInterlocks.length > 0}
	<section
		data-testid="cc-interlock-banner"
		aria-label="Pending credit card debt interlocks"
		class="mb-4 flex flex-wrap items-center justify-between gap-3 rounded-xl border border-status-warn/40 bg-status-warn-bg px-4 py-3 text-sm"
	>
		<div class="min-w-0 flex-1 space-y-0.5">
			<p class="font-semibold text-status-warn">
				{pendingInterlocks.length} uncovered credit card
				{pendingInterlocks.length === 1 ? 'deficit' : 'deficits'} ({fmt(totalDeficit)})
				{#if sourceMonthLabel}
					<span class="font-normal text-ink-secondary">from {sourceMonthLabel}</span>
				{/if}
			</p>
			<p class="text-xs text-ink-secondary">
				Choose whether to keep the deduction in Left to Budget or convert it to card debt.
			</p>
		</div>
		<button
			type="button"
			data-testid="cc-interlock-review-btn"
			onclick={onReview}
			class="shrink-0 cursor-pointer rounded-lg border border-status-warn/40 bg-surface-card px-3 py-1.5 text-xs font-semibold text-status-warn transition-colors hover:bg-surface-hover"
		>
			{readOnly ? 'View Details' : 'Review & Resolve'}
		</button>
	</section>
{/if}

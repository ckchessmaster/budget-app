<script module lang="ts">
	export const FOCUS_ALL = 'ALL';
	export const FOCUS_INCOME = 'INCOME';
</script>

<script lang="ts">
	interface Props {
		groups: string[];
		selected: string;
		onSelect: (value: string) => void;
	}

	let { groups, selected, onSelect }: Props = $props();

	let pills = $derived.by(() => {
		const seen = new Set<string>();
		const uniqueGroups: string[] = [];
		for (const g of groups) {
			const trimmed = g.trim();
			if (!trimmed || seen.has(trimmed)) continue;
			seen.add(trimmed);
			uniqueGroups.push(trimmed);
		}
		return [
			{ id: FOCUS_ALL, label: 'All Categories' },
			{ id: FOCUS_INCOME, label: 'Income' },
			...uniqueGroups.map((g) => ({ id: g, label: g }))
		];
	});
</script>

<nav
	aria-label="Category filter"
	data-testid="category-focus-pills"
	class="inline-flex items-center"
>
	<div class="relative inline-flex items-center">
		<select
			aria-label="Filter category view"
			data-testid="category-focus-select"
			value={selected}
			onchange={(e) => onSelect((e.currentTarget as HTMLSelectElement).value)}
			class="appearance-none rounded-xl border border-border bg-surface hover:bg-surface-hover pl-3.5 pr-9 py-2 text-base sm:text-sm font-semibold text-ink-primary focus:border-accent-pop focus:outline-none transition-colors cursor-pointer"
		>
			{#each pills as pill (pill.id)}
				<option value={pill.id}>{pill.label}</option>
			{/each}
		</select>
		<svg
			class="pointer-events-none absolute right-3 w-4 h-4 text-ink-secondary"
			viewBox="0 0 24 24"
			fill="none"
			stroke="currentColor"
			stroke-width="2"
			aria-hidden="true"
		>
			<path d="m6 9 6 6 6-6" />
		</svg>
	</div>
</nav>

<script lang="ts">
	import { appUpdate } from '$lib/stores/appUpdate.svelte';

	let { offsetForMobileNav = false }: { offsetForMobileNav?: boolean } = $props();

	const bottomClass = $derived(
		offsetForMobileNav
			? 'bottom-[calc(4.75rem+env(safe-area-inset-bottom,0px))] md:bottom-6'
			: 'bottom-[calc(1rem+env(safe-area-inset-bottom,0px))] md:bottom-6'
	);

	const subtitle = $derived(
		appUpdate.availableVersion
			? `Reload to update to ${appUpdate.availableVersion}.`
			: 'Reload to apply the latest update.'
	);
</script>

{#if appUpdate.shouldShow}
	<div
		data-testid="app-update-toast"
		role="status"
		aria-live="polite"
		class="fixed z-[55] left-3 right-3 sm:left-auto sm:right-6 sm:max-w-md {bottomClass}"
	>
		<div
			class="flex items-center gap-3 rounded-2xl border border-border bg-surface text-ink-primary shadow-2xl px-4 py-3"
		>
			<div class="min-w-0">
				<p class="text-sm font-semibold text-ink-primary leading-tight">New version available</p>
				<p data-testid="app-update-subtitle" class="text-xs text-ink-secondary mt-0.5 leading-snug">
					{subtitle}
				</p>
			</div>

			<div class="ml-auto flex items-center gap-1.5 shrink-0">
				<button
					type="button"
					data-testid="app-update-reload-btn"
					disabled={appUpdate.reloading}
					onclick={() => void appUpdate.applyUpdate()}
					class="inline-flex items-center gap-1.5 rounded-xl bg-accent-pop text-accent-primary-text px-3.5 py-2 text-xs font-semibold hover:opacity-90 disabled:opacity-60 transition-opacity focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-pop"
				>
					<svg
						class="w-3.5 h-3.5 {appUpdate.reloading ? 'animate-spin' : ''}"
						viewBox="0 0 24 24"
						fill="none"
						stroke="currentColor"
						stroke-width="2"
						stroke-linecap="round"
						stroke-linejoin="round"
						aria-hidden="true"
					>
						<path d="M21 12a9 9 0 1 1-2.64-6.36" />
						<path d="M21 3v6h-6" />
					</svg>
					{appUpdate.reloading ? 'Reloading…' : 'Reload'}
				</button>
				<button
					type="button"
					data-testid="app-update-dismiss-btn"
					aria-label="Dismiss update notification"
					onclick={() => appUpdate.dismiss()}
					class="shrink-0 rounded-lg p-1.5 text-ink-secondary hover:text-ink-primary hover:bg-surface-hover transition-colors focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-pop"
				>
					<svg
						class="w-4 h-4"
						viewBox="0 0 24 24"
						fill="none"
						stroke="currentColor"
						stroke-width="2"
						stroke-linecap="round"
						stroke-linejoin="round"
						aria-hidden="true"
					>
						<path d="M18 6 6 18M6 6l12 12" />
					</svg>
				</button>
			</div>
		</div>
	</div>
{/if}
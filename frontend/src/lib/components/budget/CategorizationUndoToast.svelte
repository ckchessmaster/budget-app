<script lang="ts">
	import { isUndoShortcutEvent } from '$lib/utils/categorizationUndo';

	let {
		entryId,
		label,
		undoing = false,
		error = null,
		autoDismissMs = 6000,
		onUndo,
		onDismiss
	}: {
		entryId: string;
		label: string;
		undoing?: boolean;
		error?: string | null;
		autoDismissMs?: number;
		onUndo: () => void;
		onDismiss: () => void;
	} = $props();

	// null until the reset effect seeds it from autoDismissMs, so the countdown
	// never fires onDismiss before the first tick is scheduled.
	let remainingMs = $state<number | null>(null);
	let paused = $state(false);

	const isMac =
		typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.userAgent);

	// A new action (new entryId) restarts the countdown from scratch.
	$effect(() => {
		void entryId;
		remainingMs = autoDismissMs;
	});

	// Countdown in 250ms ticks; paused while hovered/focused, while the undo is
	// in flight, or while an error is showing (the toast stays open for retry).
	$effect(() => {
		if (remainingMs === null) return;
		if (paused || undoing || error) return;
		if (remainingMs <= 0) {
			onDismiss();
			return;
		}
		const next = Math.max(0, remainingMs - 250);
		const timer = setTimeout(() => {
			remainingMs = next;
		}, 250);
		return () => clearTimeout(timer);
	});

	// Ctrl+Z / Cmd+Z triggers Undo while the toast is visible, unless the user
	// is typing in a field (the shortcut helper ignores editable targets).
	$effect(() => {
		function onKeyDown(e: KeyboardEvent) {
			if (!isUndoShortcutEvent(e)) return;
			e.preventDefault();
			if (!undoing) onUndo();
		}
		window.addEventListener('keydown', onKeyDown);
		return () => window.removeEventListener('keydown', onKeyDown);
	});
</script>

<div
	data-testid="categorization-undo-toast"
	role="status"
	aria-live="polite"
	class="fixed bottom-20 md:bottom-6 left-1/2 -translate-x-1/2 z-[60] flex items-center gap-3 w-[calc(100%-1.5rem)] max-w-md rounded-xl border border-border bg-ink-primary text-surface shadow-2xl px-4 py-3"
	onpointerenter={() => (paused = true)}
	onpointerleave={() => (paused = false)}
	onfocusin={() => (paused = true)}
	onfocusout={() => (paused = false)}
>
	<div class="min-w-0 flex-1">
		<p data-testid="categorization-undo-label" class="text-sm font-medium truncate">{label}</p>
		{#if error}
			<p data-testid="categorization-undo-error" class="text-xs text-red-300 mt-0.5">
				{error}
			</p>
		{/if}
	</div>
	<button
		type="button"
		data-testid="categorization-undo-btn"
		class="shrink-0 rounded-lg bg-accent-pop text-accent-primary-text px-3 py-1.5 text-sm font-semibold hover:opacity-90 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-pop disabled:opacity-60"
		disabled={undoing}
		onclick={() => {
			if (!undoing) onUndo();
		}}
	>
		{undoing ? 'Undoing…' : 'Undo'}
	</button>
	<span class="hidden md:inline shrink-0 text-xs opacity-60" aria-hidden="true">
		{isMac ? '⌘Z' : 'Ctrl+Z'}
	</span>
	<button
		type="button"
		data-testid="categorization-undo-dismiss-btn"
		class="shrink-0 rounded-lg p-1.5 opacity-70 hover:opacity-100 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-pop"
		aria-label="Dismiss undo notification"
		onclick={onDismiss}
	>
		<span aria-hidden="true">✕</span>
	</button>
</div>
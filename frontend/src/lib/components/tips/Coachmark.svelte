<script lang="ts">
	import { onDestroy } from 'svelte';
	import { tips } from '$lib/stores/tips.svelte';
	import { getTipsForRoute, type TipDefinition, type TipPlacement } from '$lib/tips/tips';

	interface Props {
		pathname: string;
		isDemo?: boolean;
		paused?: boolean;
	}

	let { pathname, isDemo = false, paused = false }: Props = $props();

	const VIEWPORT_MARGIN = 12;
	const TOOLTIP_GAP = 10;
	const DEFAULT_WIDTH = 296;
	const DEFAULT_HEIGHT = 172;

	let tooltipEl = $state<HTMLDivElement | null>(null);
	let domRevision = $state(0);
	let modalOpenInDom = $state(false);
	let dontShowChecked = $state(false);

	let activeTip = $state<TipDefinition | null>(null);
	let stepIndex = $state(0);
	let totalSteps = $state(0);
	let effectivePlacement = $state<TipPlacement>('bottom');
	let posTop = $state(0);
	let posLeft = $state(0);
	let arrowOffset = $state(24);
	let positioned = $state(false);

	let highlightedEl: HTMLElement | null = null;
	let currentTipId: string | null = null;
	let rafId: number | null = null;

	function clearHighlight() {
		if (highlightedEl) {
			highlightedEl.classList.remove('tip-anchor-highlight');
			highlightedEl = null;
		}
	}

	function hasActiveModalInDom(): boolean {
		if (typeof document === 'undefined') return false;
		return Boolean(document.querySelector('dialog[open], [aria-modal="true"]'));
	}

	function isElementVisible(el: HTMLElement): boolean {
		const rect = el.getBoundingClientRect();
		if (rect.width <= 0 || rect.height <= 0) return false;
		const style = window.getComputedStyle(el);
		return style.display !== 'none' && style.visibility !== 'hidden' && style.opacity !== '0';
	}

	function findAnchorElement(anchor: string): HTMLElement | null {
		if (typeof document === 'undefined') return null;
		const candidates = document.querySelectorAll<HTMLElement>(`[data-tip-anchor="${anchor}"]`);
		for (const el of candidates) {
			if (isElementVisible(el)) return el;
		}
		return null;
	}

	function choosePlacement(
		preferred: TipPlacement,
		anchorRect: DOMRect,
		tipW: number,
		tipH: number,
		vw: number,
		vh: number
	): TipPlacement {
		const spaceTop = anchorRect.top - VIEWPORT_MARGIN;
		const spaceBottom = vh - anchorRect.bottom - VIEWPORT_MARGIN;
		const spaceLeft = anchorRect.left - VIEWPORT_MARGIN;
		const spaceRight = vw - anchorRect.right - VIEWPORT_MARGIN;

		if (preferred === 'bottom') {
			if (spaceBottom >= tipH + TOOLTIP_GAP || spaceBottom >= spaceTop) return 'bottom';
			return 'top';
		}
		if (preferred === 'top') {
			if (spaceTop >= tipH + TOOLTIP_GAP || spaceTop >= spaceBottom) return 'top';
			return 'bottom';
		}
		if (preferred === 'right') {
			if (spaceRight >= tipW + TOOLTIP_GAP) return 'right';
			if (spaceLeft >= tipW + TOOLTIP_GAP) return 'left';
			return spaceBottom >= spaceTop ? 'bottom' : 'top';
		}
		if (preferred === 'left') {
			if (spaceLeft >= tipW + TOOLTIP_GAP) return 'left';
			if (spaceRight >= tipW + TOOLTIP_GAP) return 'right';
			return spaceBottom >= spaceTop ? 'bottom' : 'top';
		}
		return 'bottom';
	}

	function computePosition(anchorEl: HTMLElement, tip: TipDefinition) {
		const vw = window.innerWidth;
		const vh = window.innerHeight;
		const anchorRect = anchorEl.getBoundingClientRect();
		const tipRect = tooltipEl?.getBoundingClientRect();
		const tipW = tipRect && tipRect.width > 0 ? tipRect.width : Math.min(DEFAULT_WIDTH, vw - VIEWPORT_MARGIN * 2);
		const tipH = tipRect && tipRect.height > 0 ? tipRect.height : DEFAULT_HEIGHT;

		const placement = choosePlacement(tip.placement, anchorRect, tipW, tipH, vw, vh);
		effectivePlacement = placement;

		let top = 0;
		let left = 0;

		if (placement === 'bottom') {
			top = anchorRect.bottom + TOOLTIP_GAP;
			left = anchorRect.left + anchorRect.width / 2 - tipW / 2;
		} else if (placement === 'top') {
			top = anchorRect.top - tipH - TOOLTIP_GAP;
			left = anchorRect.left + anchorRect.width / 2 - tipW / 2;
		} else if (placement === 'right') {
			top = anchorRect.top + anchorRect.height / 2 - tipH / 2;
			left = anchorRect.right + TOOLTIP_GAP;
		} else {
			top = anchorRect.top + anchorRect.height / 2 - tipH / 2;
			left = anchorRect.left - tipW - TOOLTIP_GAP;
		}

		const maxLeft = Math.max(VIEWPORT_MARGIN, vw - tipW - VIEWPORT_MARGIN);
		const maxTop = Math.max(VIEWPORT_MARGIN, vh - tipH - VIEWPORT_MARGIN);
		posLeft = Math.min(Math.max(left, VIEWPORT_MARGIN), maxLeft);
		posTop = Math.min(Math.max(top, VIEWPORT_MARGIN), maxTop);

		if (placement === 'top' || placement === 'bottom') {
			const anchorCenterX = anchorRect.left + anchorRect.width / 2;
			arrowOffset = Math.min(Math.max(anchorCenterX - posLeft, 18), tipW - 18);
		} else {
			const anchorCenterY = anchorRect.top + anchorRect.height / 2;
			arrowOffset = Math.min(Math.max(anchorCenterY - posTop, 18), tipH - 18);
		}

		positioned = true;
	}

	function scheduleReposition() {
		if (typeof window === 'undefined') return;
		if (rafId !== null) window.cancelAnimationFrame(rafId);
		rafId = window.requestAnimationFrame(() => {
			rafId = null;
			if (!activeTip) return;
			const anchorEl = findAnchorElement(activeTip.anchor);
			if (anchorEl) {
				computePosition(anchorEl, activeTip);
			}
		});
	}

	// Track DOM mutations for async-mounted anchors and open modals
	$effect(() => {
		if (typeof document === 'undefined') return;
		modalOpenInDom = hasActiveModalInDom();

		const observer = new MutationObserver(() => {
			modalOpenInDom = hasActiveModalInDom();
			domRevision += 1;
		});
		observer.observe(document.body, {
			childList: true,
			subtree: true,
			attributes: true,
			attributeFilter: ['open', 'aria-modal', 'data-tip-anchor', 'hidden']
		});

		const onViewportChange = () => scheduleReposition();
		window.addEventListener('resize', onViewportChange);
		window.addEventListener('scroll', onViewportChange, true);

		return () => {
			observer.disconnect();
			window.removeEventListener('resize', onViewportChange);
			window.removeEventListener('scroll', onViewportChange, true);
		};
	});

	// Retry timers for route transitions / async data fetches
	$effect(() => {
		void pathname;
		void isDemo;
		void tips.dismissed;
		void tips.disabled;
		if (typeof window === 'undefined') return;
		const t1 = window.setTimeout(() => (domRevision += 1), 100);
		const t2 = window.setTimeout(() => (domRevision += 1), 350);
		const t3 = window.setTimeout(() => (domRevision += 1), 800);
		return () => {
			window.clearTimeout(t1);
			window.clearTimeout(t2);
			window.clearTimeout(t3);
		};
	});

	// Resolve active tip, apply highlight ring, and compute coordinates
	$effect(() => {
		void domRevision;
		const isPaused = paused || modalOpenInDom;
		const allRouteTips = getTipsForRoute(pathname, isDemo);
		const remaining = tips.activeTipsForRoute(pathname, isDemo);

		if (isPaused || remaining.length === 0) {
			currentTipId = null;
			activeTip = null;
			positioned = false;
			clearHighlight();
			return;
		}

		let resolved: TipDefinition | null = null;
		let resolvedEl: HTMLElement | null = null;
		for (const candidate of remaining) {
			const el = findAnchorElement(candidate.anchor);
			if (el) {
				resolved = candidate;
				resolvedEl = el;
				break;
			}
		}

		if (!resolved || !resolvedEl) {
			currentTipId = null;
			activeTip = null;
			positioned = false;
			clearHighlight();
			return;
		}

		if (currentTipId !== resolved.id) {
			currentTipId = resolved.id;
			dontShowChecked = false;
		}

		activeTip = resolved;
		totalSteps = allRouteTips.length;
		const idx = allRouteTips.findIndex((t) => t.id === resolved.id);
		stepIndex = idx >= 0 ? idx + 1 : 1;

		if (highlightedEl !== resolvedEl) {
			clearHighlight();
			resolvedEl.classList.add('tip-anchor-highlight');
			highlightedEl = resolvedEl;
		}

		computePosition(resolvedEl, resolved);
	});

	// Re-measure once tooltipEl mounts or changes content
	$effect(() => {
		if (!activeTip || !tooltipEl) return;
		scheduleReposition();
	});

	onDestroy(() => {
		clearHighlight();
		if (rafId !== null && typeof window !== 'undefined') {
			window.cancelAnimationFrame(rafId);
		}
	});

	function handleDismiss() {
		if (!activeTip) return;
		const id = activeTip.id;
		if (dontShowChecked) {
			void tips.setDisabled(true);
		} else {
			void tips.dismiss(id);
		}
	}
</script>

{#if activeTip}
	<div
		bind:this={tooltipEl}
		role="region"
		aria-label="Onboarding tip"
		data-testid="coachmark-tooltip"
		data-tip-id={activeTip.id}
		data-placement={effectivePlacement}
		style="top: {posTop}px; left: {posLeft}px; visibility: {positioned ? 'visible' : 'hidden'};"
		class="fixed z-[45] w-[min(296px,calc(100vw-24px))] rounded-xl border border-border bg-surface p-3.5 shadow-xl text-ink-primary"
	>
		<!-- Directional arrow -->
		{#if effectivePlacement === 'bottom'}
			<div
				aria-hidden="true"
				style="left: {arrowOffset - 6}px;"
				class="absolute -top-[7px] w-3 h-3 rotate-45 border-l border-t border-border bg-surface"
			></div>
		{:else if effectivePlacement === 'top'}
			<div
				aria-hidden="true"
				style="left: {arrowOffset - 6}px;"
				class="absolute -bottom-[7px] w-3 h-3 rotate-45 border-r border-b border-border bg-surface"
			></div>
		{:else if effectivePlacement === 'right'}
			<div
				aria-hidden="true"
				style="top: {arrowOffset - 6}px;"
				class="absolute -left-[7px] w-3 h-3 rotate-45 border-l border-b border-border bg-surface"
			></div>
		{:else}
			<div
				aria-hidden="true"
				style="top: {arrowOffset - 6}px;"
				class="absolute -right-[7px] w-3 h-3 rotate-45 border-r border-t border-border bg-surface"
			></div>
		{/if}

		<div class="flex items-center justify-between gap-2 mb-1.5">
			<span
				data-testid="coachmark-step"
				class="text-[11px] font-semibold uppercase tracking-wider text-accent-pop"
			>
				Tip {stepIndex} / {totalSteps}
			</span>
			<button
				type="button"
				aria-label="Dismiss tip"
				data-testid="coachmark-close-btn"
				onclick={handleDismiss}
				class="p-0.5 rounded-md text-ink-muted hover:text-ink-primary hover:bg-surface-hover transition-colors"
			>
				<svg class="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
					<path d="M18 6 6 18M6 6l12 12" />
				</svg>
			</button>
		</div>

		<h3 class="text-sm font-semibold text-ink-primary leading-snug">
			{activeTip.title}
		</h3>
		<p class="mt-1 text-xs text-ink-secondary leading-relaxed">
			{activeTip.body}
		</p>

		<div class="mt-3 pt-2.5 border-t border-border flex items-center justify-between gap-2">
			<label class="inline-flex items-center gap-1.5 text-[11px] text-ink-secondary cursor-pointer select-none">
				<input
					type="checkbox"
					data-testid="coachmark-dont-show-checkbox"
					bind:checked={dontShowChecked}
					class="rounded border-border text-accent-pop focus:ring-accent-pop"
				/>
				<span>Don't show tips</span>
			</label>
			<button
				type="button"
				data-testid="coachmark-got-it-btn"
				onclick={handleDismiss}
				class="px-3 py-1 rounded-lg text-xs font-semibold bg-accent-pop text-white hover:opacity-90 transition-opacity"
			>
				Got it
			</button>
		</div>
	</div>
{/if}

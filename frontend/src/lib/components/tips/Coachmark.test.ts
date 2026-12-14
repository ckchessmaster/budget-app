import { fireEvent, render, waitFor } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { tips } from '$lib/stores/tips.svelte';
import Coachmark from './Coachmark.svelte';

const { fetchTipsMock, updateTipsMock, serverDismissed } = vi.hoisted(() => {
	const serverDismissed = new Set<string>();
	return {
		serverDismissed,
		fetchTipsMock: vi.fn().mockImplementation(async () => ({
			disabled: false,
			dismissed: Array.from(serverDismissed)
		})),
		updateTipsMock: vi.fn().mockImplementation(async (payload: { dismiss_id?: string; disabled?: boolean; reset?: boolean }) => {
			if (payload.reset) {
				serverDismissed.clear();
				return { disabled: false, dismissed: [] };
			}
			if (payload.dismiss_id) {
				serverDismissed.add(payload.dismiss_id);
			}
			return {
				disabled: Boolean(payload.disabled),
				dismissed: Array.from(serverDismissed)
			};
		})
	};
});

vi.mock('$lib/api/tips', () => ({
	fetchTipsPreferences: fetchTipsMock,
	updateTipsPreferences: updateTipsMock
}));

function createAnchor(name: string, rect: Partial<DOMRect> = {}): HTMLElement {
	const el = document.createElement('div');
	el.setAttribute('data-tip-anchor', name);
	const fullRect: DOMRect = {
		x: rect.left ?? 100,
		y: rect.top ?? 120,
		left: rect.left ?? 100,
		top: rect.top ?? 120,
		right: (rect.left ?? 100) + (rect.width ?? 160),
		bottom: (rect.top ?? 120) + (rect.height ?? 36),
		width: rect.width ?? 160,
		height: rect.height ?? 36,
		toJSON: () => ({})
	};
	el.getBoundingClientRect = () => fullRect;
	document.body.appendChild(el);
	return el;
}

describe('Coachmark.svelte', () => {
	beforeEach(() => {
		window.localStorage.clear();
		document.body.innerHTML = '';
		serverDismissed.clear();
		tips.resetOnLogout();
		fetchTipsMock.mockClear();
		updateTipsMock.mockClear();
		Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1024 });
		Object.defineProperty(window, 'innerHeight', { configurable: true, value: 768 });
	});

	afterEach(() => {
		document.body.innerHTML = '';
		tips.resetOnLogout();
	});

	it('resolves the first mounted anchor, highlights it, and advances on Got it', async () => {
		// budget.summary is not mounted; budget.income and budget.categories are
		const incomeEl = createAnchor('budget-income', { left: 80, top: 100, width: 200, height: 40 });
		const catsEl = createAnchor('budget-categories', { left: 80, top: 240, width: 300, height: 120 });

		const { getByTestId, queryByTestId } = render(Coachmark, {
			props: { pathname: '/budget', isDemo: false, paused: false }
		});

		await waitFor(() => {
			expect(getByTestId('coachmark-tooltip').getAttribute('data-tip-id')).toBe('budget.income');
		});
		expect(incomeEl.classList.contains('tip-anchor-highlight')).toBe(true);
		expect(getByTestId('coachmark-step').textContent?.trim()).toBe('Tip 2 / 5');

		await fireEvent.click(getByTestId('coachmark-got-it-btn'));

		await waitFor(() => {
			expect(getByTestId('coachmark-tooltip').getAttribute('data-tip-id')).toBe('budget.categories');
		});
		expect(incomeEl.classList.contains('tip-anchor-highlight')).toBe(false);
		expect(catsEl.classList.contains('tip-anchor-highlight')).toBe(true);

		await fireEvent.click(getByTestId('coachmark-got-it-btn'));
		await waitFor(() => {
			expect(queryByTestId('coachmark-tooltip')).toBeNull();
		});
		expect(catsEl.classList.contains('tip-anchor-highlight')).toBe(false);
	});

	it('disables all tips when "Don\'t show tips" is checked before dismissing', async () => {
		createAnchor('accounts-connect');
		createAnchor('accounts-add-manual');

		const { getByTestId, queryByTestId } = render(Coachmark, {
			props: { pathname: '/accounts', isDemo: false, paused: false }
		});

		await waitFor(() => {
			expect(getByTestId('coachmark-tooltip').getAttribute('data-tip-id')).toBe('accounts.connect');
		});

		await fireEvent.click(getByTestId('coachmark-dont-show-checkbox'));
		await fireEvent.click(getByTestId('coachmark-got-it-btn'));

		await waitFor(() => {
			expect(queryByTestId('coachmark-tooltip')).toBeNull();
		});
		expect(tips.disabled).toBe(true);
		expect(updateTipsMock).toHaveBeenCalledWith({ disabled: true });
	});

	it('pauses when paused prop or an open modal/dialog is present', async () => {
		const anchor = createAnchor('rules-create');
		const { getByTestId, queryByTestId, rerender } = render(Coachmark, {
			props: { pathname: '/rules', isDemo: false, paused: false }
		});

		await waitFor(() => {
			expect(getByTestId('coachmark-tooltip')).toBeTruthy();
		});
		expect(anchor.classList.contains('tip-anchor-highlight')).toBe(true);

		await rerender({ pathname: '/rules', isDemo: false, paused: true });
		await waitFor(() => {
			expect(queryByTestId('coachmark-tooltip')).toBeNull();
		});
		expect(anchor.classList.contains('tip-anchor-highlight')).toBe(false);

		await rerender({ pathname: '/rules', isDemo: false, paused: false });
		await waitFor(() => {
			expect(getByTestId('coachmark-tooltip')).toBeTruthy();
		});

		const modal = document.createElement('div');
		modal.setAttribute('aria-modal', 'true');
		document.body.appendChild(modal);

		await waitFor(() => {
			expect(queryByTestId('coachmark-tooltip')).toBeNull();
		});
	});

	it('flips placement from bottom to top and clamps horizontally near viewport edges', async () => {
		// Anchor near bottom-right corner on a narrow 375px mobile viewport
		Object.defineProperty(window, 'innerWidth', { configurable: true, value: 375 });
		Object.defineProperty(window, 'innerHeight', { configurable: true, value: 667 });
		createAnchor('budget-summary', { left: 310, top: 610, width: 50, height: 40 });

		const { getByTestId } = render(Coachmark, {
			props: { pathname: '/budget', isDemo: false, paused: false }
		});

		await waitFor(() => {
			const tipEl = getByTestId('coachmark-tooltip');
			expect(tipEl.getAttribute('data-placement')).toBe('top');
			const leftPx = parseFloat(tipEl.style.left);
			expect(leftPx).toBeGreaterThanOrEqual(12);
			expect(leftPx).toBeLessThanOrEqual(375 - 12);
		});
	});
});

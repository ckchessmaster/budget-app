import { beforeEach, describe, expect, it, vi } from 'vitest';
import { getTipsForRoute, normalizeTipRoute } from '$lib/tips/tips';
import { TIPS_STORAGE_KEY, TipsStore } from './tips.svelte';

const { fetchTipsMock, updateTipsMock } = vi.hoisted(() => ({
	fetchTipsMock: vi.fn(),
	updateTipsMock: vi.fn()
}));

vi.mock('$lib/api/tips', () => ({
	fetchTipsPreferences: fetchTipsMock,
	updateTipsPreferences: updateTipsMock
}));

describe('tips catalog & routing', () => {
	it('normalizes primary routes and excludes admin/public routes', () => {
		expect(normalizeTipRoute('/')).toBe('/budget');
		expect(normalizeTipRoute('/budget')).toBe('/budget');
		expect(normalizeTipRoute('/accounts')).toBe('/accounts');
		expect(normalizeTipRoute('/rules')).toBe('/rules');
		expect(normalizeTipRoute('/receipts')).toBe('/receipts');
		expect(normalizeTipRoute('/settings')).toBe('/settings');
		expect(normalizeTipRoute('/admin')).toBeNull();
		expect(normalizeTipRoute('/login')).toBeNull();
		expect(normalizeTipRoute('/invite/abc')).toBeNull();
	});

	it('includes demoOnly tips only when isDemo is true', () => {
		const regular = getTipsForRoute('/budget', false);
		const demo = getTipsForRoute('/budget', true);
		expect(regular.some((t) => t.demoOnly)).toBe(false);
		expect(demo.some((t) => t.demoOnly && t.id === 'budget.demo-simulator')).toBe(true);
	});
});

describe('TipsStore', () => {
	beforeEach(() => {
		window.localStorage.clear();
		fetchTipsMock.mockReset();
		updateTipsMock.mockReset();
	});

	it('loads remote preferences and persists to localStorage', async () => {
		fetchTipsMock.mockResolvedValue({
			disabled: false,
			dismissed: ['budget.summary']
		});

		const store = new TipsStore();
		await store.load();

		expect(store.loaded).toBe(true);
		expect(store.disabled).toBe(false);
		expect(store.dismissed).toEqual(['budget.summary']);
		expect(store.isDismissed('budget.summary')).toBe(true);
		expect(store.activeTipsForRoute('/budget', false).some((t) => t.id === 'budget.summary')).toBe(false);

		const cached = JSON.parse(window.localStorage.getItem(TIPS_STORAGE_KEY) || '{}');
		expect(cached.dismissed).toEqual(['budget.summary']);
	});

	it('reconciles offline dismissals when load() succeeds', async () => {
		updateTipsMock.mockRejectedValueOnce(new Error('offline'));
		const store = new TipsStore();
		await store.dismiss('accounts.connect');
		expect(store.dismissed).toEqual(['accounts.connect']);

		fetchTipsMock.mockResolvedValue({
			disabled: false,
			dismissed: ['budget.summary']
		});
		updateTipsMock.mockResolvedValue({
			disabled: false,
			dismissed: ['budget.summary', 'accounts.connect']
		});

		await store.load();
		expect(updateTipsMock).toHaveBeenCalledWith({ dismiss_id: 'accounts.connect' });
		expect(store.dismissed).toEqual(['budget.summary', 'accounts.connect']);
	});

	it('supports setDisabled, reset, and resetOnLogout', async () => {
		updateTipsMock.mockResolvedValue({ disabled: true, dismissed: ['budget.summary'] });
		const store = new TipsStore();
		await store.setDisabled(true);
		expect(store.disabled).toBe(true);
		expect(store.activeTipsForRoute('/budget', false)).toEqual([]);

		updateTipsMock.mockResolvedValue({ disabled: false, dismissed: [] });
		await store.reset();
		expect(store.disabled).toBe(false);
		expect(store.dismissed).toEqual([]);
		expect(store.activeTipsForRoute('/budget', false).length).toBeGreaterThan(0);

		store.resetOnLogout();
		expect(store.loaded).toBe(false);
		expect(store.dismissed).toEqual([]);
		expect(window.localStorage.getItem(TIPS_STORAGE_KEY)).toBeNull();
	});
});

import { beforeEach, describe, expect, it, vi } from 'vitest';
import { dismissPendingAlerts, fetchAllTransactions, fetchPendingAlerts } from './transactions';

function makeRawTx(id: string, date = '2026-11-15') {
	return {
		id,
		account_id: 'acct-1',
		origin: 'BANK_FEED',
		status: 'POSTED',
		amount: 25.0,
		merchant_raw: 'Venmo',
		category_id: 'cat-groceries',
		transaction_date: date,
		is_cleared: true,
		is_transfer: false
	};
}

describe('fetchAllTransactions', () => {
	beforeEach(() => {
		vi.restoreAllMocks();
	});

	it('fetches a single page when total fits within page limit', async () => {
		const fetchMock = vi.fn().mockResolvedValue({
			ok: true,
			json: async () => ({
				items: [makeRawTx('tx-1'), makeRawTx('tx-2')],
				total: 2
			})
		});
		vi.stubGlobal('fetch', fetchMock);

		const res = await fetchAllTransactions({ month: '2026-11' });
		expect(fetchMock).toHaveBeenCalledTimes(1);
		expect(res.items.map((t) => t.id)).toEqual(['tx-1', 'tx-2']);
		expect(res.total).toBe(2);
	});

	it('paginates across multiple pages and deduplicates items when month has over 200 transactions', async () => {
		const page1 = Array.from({ length: 200 }, (_, i) => makeRawTx(`tx-${i + 1}`, '2026-11-20'));
		const page2 = [
			makeRawTx('tx-200', '2026-11-20'), // duplicate shift from concurrent insert
			makeRawTx('tx-201', '2026-10-16'),
			makeRawTx('tx-202', '2026-09-20')
		];

		const fetchMock = vi
			.fn()
			.mockResolvedValueOnce({
				ok: true,
				json: async () => ({ items: page1, total: 202 })
			})
			.mockResolvedValueOnce({
				ok: true,
				json: async () => ({ items: page2, total: 202 })
			});
		vi.stubGlobal('fetch', fetchMock);

		const res = await fetchAllTransactions({ month: '2026-11' });
		expect(fetchMock).toHaveBeenCalledTimes(2);
		expect(fetchMock.mock.calls[0][0]).toContain('page=1&limit=200');
		expect(fetchMock.mock.calls[1][0]).toContain('page=2&limit=200');
		expect(res.items.length).toBe(202);
		expect(res.items.some((t) => t.id === 'tx-201')).toBe(true);
		expect(res.items.some((t) => t.id === 'tx-202')).toBe(true);
	});
});

describe('pending alerts API', () => {
	beforeEach(() => {
		vi.restoreAllMocks();
	});

	it('fetchPendingAlerts maps snake_case rows into PendingAlertItem models', async () => {
		const fetchMock = vi.fn().mockResolvedValue({
			ok: true,
			json: async () => ({
				alerts: [
					{
						id: 'alert-1',
						account_id: 'acct-1',
						account_name: 'Main Checking',
						transaction_id: 'tx-1',
						provider: 'SIMPLEFIN',
						kind: 'DROPPED',
						merchant_name: 'Carters, Inc.',
						amount: -19.98,
						transaction_date: '2026-12-05',
						created_at: '2026-12-07T00:00:00Z',
						notified_at: null
					}
				]
			})
		});
		vi.stubGlobal('fetch', fetchMock);

		const alerts = await fetchPendingAlerts();
		expect(fetchMock.mock.calls[0][0]).toContain('/api/v1/transactions/pending-alerts');
		expect(alerts).toHaveLength(1);
		expect(alerts[0]).toMatchObject({
			id: 'alert-1',
			accountId: 'acct-1',
			accountName: 'Main Checking',
			kind: 'DROPPED',
			merchantName: 'Carters, Inc.',
			amount: -19.98,
			transactionDate: '2026-12-05'
		});
	});

	it('fetchPendingAlerts returns an empty list when the API sends no alerts', async () => {
		vi.stubGlobal(
			'fetch',
			vi.fn().mockResolvedValue({ ok: true, json: async () => ({ alerts: null }) })
		);
		await expect(fetchPendingAlerts()).resolves.toEqual([]);
	});

	it('dismissPendingAlerts posts a single alert id and reports the dismissed count', async () => {
		const fetchMock = vi.fn().mockResolvedValue({
			ok: true,
			json: async () => ({ dismissed: 1 })
		});
		vi.stubGlobal('fetch', fetchMock);

		const dismissed = await dismissPendingAlerts({ id: 'alert-1' });
		expect(fetchMock.mock.calls[0][0]).toContain('/api/v1/transactions/pending-alerts/dismiss');
		expect(fetchMock.mock.calls[0][1].method).toBe('POST');
		expect(JSON.parse(fetchMock.mock.calls[0][1].body)).toEqual({ id: 'alert-1' });
		expect(dismissed).toBe(1);
	});

	it('dismissPendingAlerts posts dismiss_all when requested', async () => {
		const fetchMock = vi.fn().mockResolvedValue({
			ok: true,
			json: async () => ({ dismissed: 3 })
		});
		vi.stubGlobal('fetch', fetchMock);

		const dismissed = await dismissPendingAlerts({ dismissAll: true });
		expect(JSON.parse(fetchMock.mock.calls[0][1].body)).toEqual({ dismiss_all: true });
		expect(dismissed).toBe(3);
	});

	it('dismissPendingAlerts throws on a non-ok response', async () => {
		vi.stubGlobal(
			'fetch',
			vi.fn().mockResolvedValue({ ok: false, status: 500, json: async () => ({}) })
		);
		await expect(dismissPendingAlerts({ dismissAll: true })).rejects.toThrow(/500/);
	});
});

import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fetchAllTransactions } from './transactions';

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

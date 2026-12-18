import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { runFeedMigrationPreview, startFeedMigrationPreview } from './migration';

vi.mock('$lib/config', () => ({
	getAppConfig: () => ({ apiBaseUrl: 'http://localhost:8080' })
}));

vi.mock('./headers', () => {
	const buildAuthHeaders = vi.fn().mockResolvedValue({
		Authorization: 'Bearer test-token',
		'Content-Type': 'application/json'
	});
	return {
		buildAuthHeaders,
		authFetch: vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) =>
			fetch(input, { ...init, headers: await buildAuthHeaders() })
		)
	};
});

describe('migration api client', () => {
	const fetchMock = vi.fn();

	beforeEach(() => {
		vi.stubGlobal('fetch', fetchMock);
	});

	afterEach(() => {
		vi.unstubAllGlobals();
		vi.clearAllMocks();
	});

	it('starts preview workflow and polls until COMPLETED', async () => {
		fetchMock
			.mockResolvedValueOnce({
				ok: true,
				json: async () => ({
					workflow_id: 'feed-migration-preview-ws1-123',
					status: 'accepted'
				})
			})
			.mockResolvedValueOnce({
				ok: true,
				json: async () => ({
					workflow_id: 'feed-migration-preview-ws1-123',
					status: 'COMPLETED',
					result: {
						target_provider: 'plaid',
						previewed_at: '2026-12-10T00:00:00Z',
						accounts: [
							{
								source_account_id: 'pa-1',
								source_name: 'Regions Checking',
								current_provider: 'simplefin',
								balance_differs: false,
								skipped_historical_count: 10,
								adopted_in_place_count: 3,
								settled_pending_count: 1,
								new_insert_count: 2,
								skipped_closed_month_count: 0,
								fetched_tx_count: 16,
								unmatched_old_pending: [],
								samples: []
							}
						]
					}
				})
			});

		const result = await runFeedMigrationPreview({
			target_provider: 'plaid',
			plaid_item_id: 'item-1',
			mappings: [{ source_account_id: 'pa-1', budget_account_id: 'acct-1' }]
		});

		expect(result.target_provider).toBe('plaid');
		expect(result.accounts[0].adopted_in_place_count).toBe(3);
		expect(fetchMock).toHaveBeenNthCalledWith(
			1,
			'http://localhost:8080/api/v1/bank/migration/preview',
			expect.objectContaining({ method: 'POST' })
		);
		expect(fetchMock).toHaveBeenNthCalledWith(
			2,
			'http://localhost:8080/api/v1/bank/workflow-status/feed-migration-preview-ws1-123',
			expect.any(Object)
		);
	});

	it('surfaces API error on preview start failure', async () => {
		fetchMock.mockResolvedValueOnce({
			ok: false,
			status: 400,
			json: async () => ({ error: 'cutover_date must be YYYY-MM-DD' })
		});

		await expect(
			startFeedMigrationPreview({
				target_provider: 'simplefin',
				cutover_date: 'invalid',
				mappings: [{ source_account_id: 'sf-1' }]
			})
		).rejects.toThrow('cutover_date must be YYYY-MM-DD');
	});
});

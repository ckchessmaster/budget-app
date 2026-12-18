import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
	createPlaidLinkToken,
	exchangePlaidPublicToken,
	fetchPlaidStatus,
	linkPlaidAccounts,
	logPlaidLinkEvent,
	removePlaidItem
} from './plaid';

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
		authFetch: vi.fn(async (input: RequestInfo | URL, init: { auth?: unknown; headers?: HeadersInit } = {}) => {
			const { auth: _auth, ...rest } = init;
			return fetch(input, { ...rest, headers: await buildAuthHeaders() });
		})
	};
});

describe('plaid api client', () => {
	const fetchMock = vi.fn();

	beforeEach(() => {
		vi.stubGlobal('fetch', fetchMock);
	});

	afterEach(() => {
		vi.unstubAllGlobals();
		vi.clearAllMocks();
	});

	it('fetches Plaid status', async () => {
		fetchMock.mockResolvedValueOnce({
			ok: true,
			json: async () => ({
				configured: true,
				env: 'sandbox',
				is_demo: false,
				plaid_enabled: true,
				max_allowed_items: 2,
				active_items_count: 1,
				global_trial_mode: true,
				global_item_limit: 10,
				global_lifetime_items_created: 3,
				items: []
			})
		});
		const res = await fetchPlaidStatus();
		expect(res.plaid_enabled).toBe(true);
		expect(fetchMock).toHaveBeenCalledWith(
			'http://localhost:8080/api/v1/plaid/status',
			expect.any(Object)
		);
	});

	it('creates link token for new link and update mode', async () => {
		fetchMock.mockResolvedValue({
			ok: true,
			json: async () => ({ link_token: 'link-tok-1', expiration: '2026-12-01T00:00:00Z' })
		});
		await createPlaidLinkToken();
		expect(fetchMock).toHaveBeenLastCalledWith(
			'http://localhost:8080/api/v1/plaid/link-token',
			expect.objectContaining({ method: 'POST', body: '{}' })
		);

		await createPlaidLinkToken('item-123');
		expect(fetchMock).toHaveBeenLastCalledWith(
			'http://localhost:8080/api/v1/plaid/link-token',
			expect.objectContaining({ method: 'POST', body: '{"item_id":"item-123"}' })
		);
	});

	it('exchanges public token, links accounts, and removes item', async () => {
		fetchMock
			.mockResolvedValueOnce({
				ok: true,
				json: async () => ({ item: { id: 'it-1' }, accounts: [] })
			})
			.mockResolvedValueOnce({
				ok: true,
				json: async () => ({ workflow_id: 'wf-1', status: 'accepted' })
			})
			.mockResolvedValueOnce({ ok: true });

		await exchangePlaidPublicToken({
			public_token: 'pub-1',
			institution_id: 'ins_venmo',
			institution_name: 'Venmo'
		});
		const linkRes = await linkPlaidAccounts('it-1', [
			{ plaid_account_id: 'pa-1', name: 'Venmo - Personal', type: 'checking' }
		]);
		expect(linkRes.workflow_id).toBe('wf-1');
		await removePlaidItem('it-1');
		expect(fetchMock).toHaveBeenLastCalledWith(
			'http://localhost:8080/api/v1/plaid/items/it-1',
			expect.objectContaining({ method: 'DELETE' })
		);
	});

	it('posts diagnostic link events to backend', async () => {
		fetchMock.mockResolvedValueOnce({ ok: true });
		await logPlaidLinkEvent({
			event_type: 'EXIT',
			link_session_id: 'sess-123',
			status: 'requires_questions',
			error_code: 'INSTITUTION_NOT_RESPONDING'
		});
		expect(fetchMock).toHaveBeenLastCalledWith(
			'http://localhost:8080/api/v1/plaid/link-events',
			expect.objectContaining({
				method: 'POST',
				body: JSON.stringify({
					event_type: 'EXIT',
					link_session_id: 'sess-123',
					status: 'requires_questions',
					error_code: 'INSTITUTION_NOT_RESPONDING'
				})
			})
		);
	});
});

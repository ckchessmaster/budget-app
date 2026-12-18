import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { mockGetValidToken, mockForceRenewToken } = vi.hoisted(() => ({
	mockGetValidToken: vi.fn(),
	mockForceRenewToken: vi.fn()
}));

vi.mock('$app/environment', () => ({ browser: true }));

vi.mock('$lib/stores/auth.svelte', () => ({
	auth: {
		getValidToken: mockGetValidToken,
		forceRenewToken: mockForceRenewToken
	}
}));

import { ACTIVE_WORKSPACE_STORAGE_KEY, authFetch } from './headers';

describe('authFetch', () => {
	const fetchMock = vi.fn();

	beforeEach(() => {
		vi.stubGlobal('fetch', fetchMock);
		window.localStorage.setItem(ACTIVE_WORKSPACE_STORAGE_KEY, 'ws-123');
	});

	afterEach(() => {
		vi.unstubAllGlobals();
		vi.clearAllMocks();
		window.localStorage.clear();
	});

	it('attaches auth and workspace headers on normal requests', async () => {
		mockGetValidToken.mockResolvedValue('tok-1');
		fetchMock.mockResolvedValueOnce(new Response(JSON.stringify({ ok: true }), { status: 200 }));

		const res = await authFetch('/api/v1/test', { method: 'POST', body: '{}' });
		expect(res.status).toBe(200);
		expect(fetchMock).toHaveBeenCalledTimes(1);

		const headers = fetchMock.mock.calls[0][1].headers as Record<string, string>;
		expect(headers['Authorization']).toBe('Bearer tok-1');
		expect(headers['X-Workspace-ID']).toBe('ws-123');
		expect(headers['Content-Type']).toBe('application/json');
		expect(mockForceRenewToken).not.toHaveBeenCalled();
	});

	it('retries once after forcing a silent renewal on HTTP 401', async () => {
		mockGetValidToken
			.mockResolvedValueOnce('tok-stale')
			.mockResolvedValueOnce('tok-fresh');
		mockForceRenewToken.mockResolvedValueOnce('tok-fresh');

		fetchMock
			.mockResolvedValueOnce(new Response('unauthorized', { status: 401 }))
			.mockResolvedValueOnce(new Response(JSON.stringify({ ok: true }), { status: 200 }));

		const res = await authFetch('/api/v1/test');
		expect(res.status).toBe(200);
		expect(mockForceRenewToken).toHaveBeenCalledTimes(1);
		expect(fetchMock).toHaveBeenCalledTimes(2);

		const firstHeaders = fetchMock.mock.calls[0][1].headers as Record<string, string>;
		const retryHeaders = fetchMock.mock.calls[1][1].headers as Record<string, string>;
		expect(firstHeaders['Authorization']).toBe('Bearer tok-stale');
		expect(retryHeaders['Authorization']).toBe('Bearer tok-fresh');
	});

	it('does not retry if forceRenewToken returns null', async () => {
		mockGetValidToken.mockResolvedValueOnce('tok-stale');
		mockForceRenewToken.mockResolvedValueOnce(null);
		fetchMock.mockResolvedValueOnce(new Response('unauthorized', { status: 401 }));

		const res = await authFetch('/api/v1/test');
		expect(res.status).toBe(401);
		expect(mockForceRenewToken).toHaveBeenCalledTimes(1);
		expect(fetchMock).toHaveBeenCalledTimes(1);
	});
});

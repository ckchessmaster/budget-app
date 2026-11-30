import { afterEach, describe, expect, it, vi } from 'vitest';
import { deleteFutureMonthBudgets } from './budget';
import { registerActiveWorkspaceProvider } from './headers';

const { getValidTokenMock, getAppConfigMock } = vi.hoisted(() => ({
	getValidTokenMock: vi.fn().mockResolvedValue('test-jwt-token'),
	getAppConfigMock: vi.fn().mockReturnValue({ apiBaseUrl: 'http://localhost:8080' })
}));

vi.mock('$lib/stores/auth.svelte', () => ({ auth: { getValidToken: getValidTokenMock } }));
vi.mock('$lib/config', () => ({ getAppConfig: getAppConfigMock }));

function json(status: number, body: unknown): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { 'Content-Type': 'application/json' }
	});
}

describe('deleteFutureMonthBudgets', () => {
	const originalFetch = globalThis.fetch;

	afterEach(() => {
		globalThis.fetch = originalFetch;
		registerActiveWorkspaceProvider(() => '');
	});

	it('sends DELETE with Authorization and X-Workspace-ID headers', async () => {
		registerActiveWorkspaceProvider(() => 'ws-123');
		const fetchMock = vi.fn<typeof fetch>(async () =>
			json(200, { status: 'deleted', deleted_count: 5 })
		);
		globalThis.fetch = fetchMock;

		const res = await deleteFutureMonthBudgets();
		expect(res).toEqual({ status: 'deleted', deleted_count: 5 });

		expect(fetchMock).toHaveBeenCalledTimes(1);
		const [url, init] = fetchMock.mock.calls[0];
		expect(url).toBe('http://localhost:8080/api/v1/budget/future-months');
		expect(init?.method).toBe('DELETE');
		expect(init?.headers).toMatchObject({
			Authorization: 'Bearer test-jwt-token',
			'X-Workspace-ID': 'ws-123',
			'Content-Type': 'application/json'
		});
	});

	it('throws backend error message on failure', async () => {
		globalThis.fetch = vi.fn(async () =>
			json(401, { error: 'unauthorized' })
		) as unknown as typeof fetch;

		await expect(deleteFutureMonthBudgets()).rejects.toThrow('unauthorized');
	});
});

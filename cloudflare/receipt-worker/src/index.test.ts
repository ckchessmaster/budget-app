import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import worker, { type Env } from './index';

const ENV: Env = {
	WEBHOOK_URL: 'https://budget.example.com/api/v1/webhooks/receipts',
	RECEIPT_WEBHOOK_SECRET: 'test-secret'
};

function makeMessage(): ForwardableEmailMessage & { setReject: ReturnType<typeof vi.fn> } {
	return {
		from: 'forwarding-noreply@google.com',
		to: 'w_00000000@example.com',
		raw: new Uint8Array([0x48, 0x65, 0x6c, 0x6c, 0x6f]),
		setReject: vi.fn()
	} as unknown as ForwardableEmailMessage & { setReject: ReturnType<typeof vi.fn> };
}

function stubFetch(impl: () => Promise<Response>): ReturnType<typeof vi.fn> {
	const fetchMock = vi.fn(impl);
	vi.stubGlobal('fetch', fetchMock);
	return fetchMock;
}

beforeEach(() => {
	vi.spyOn(console, 'error').mockImplementation(() => {});
});

afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe('email handler', () => {
	it('permanently rejects when the worker is misconfigured', async () => {
		const fetchMock = stubFetch(() => Promise.resolve(new Response(null, { status: 202 })));
		const message = makeMessage();

		await expect(
			worker.email(message, { ...ENV, WEBHOOK_URL: '' }, {} as ExecutionContext)
		).resolves.toBeUndefined();

		expect(message.setReject).toHaveBeenCalledWith('Receipt webhook is not configured');
		expect(fetchMock).not.toHaveBeenCalled();
	});

	it('accepts delivery when the webhook returns 2xx', async () => {
		const fetchMock = stubFetch(() => Promise.resolve(new Response(null, { status: 202 })));
		const message = makeMessage();

		await expect(worker.email(message, ENV, {} as ExecutionContext)).resolves.toBeUndefined();

		expect(message.setReject).not.toHaveBeenCalled();
		expect(fetchMock).toHaveBeenCalledTimes(1);
	});

	it('permanently rejects on 401 (wrong shared secret)', async () => {
		stubFetch(() => Promise.resolve(new Response('invalid_webhook_signature', { status: 401 })));
		const message = makeMessage();

		await expect(worker.email(message, ENV, {} as ExecutionContext)).resolves.toBeUndefined();

		expect(message.setReject).toHaveBeenCalledWith('Upstream webhook rejected delivery (401)');
	});

	it.each([522, 500, 503])('throws for retry on upstream %i instead of rejecting', async (status) => {
		stubFetch(() =>
			Promise.resolve(new Response('origin error', { status, statusText: 'Upstream error' }))
		);
		const message = makeMessage();

		await expect(worker.email(message, ENV, {} as ExecutionContext)).rejects.toThrow(
			new RegExp(`temporarily unavailable \\(${status}\\)`)
		);

		expect(message.setReject).not.toHaveBeenCalled();
	});

	it('throws for retry on 429 rate limiting', async () => {
		stubFetch(() => Promise.resolve(new Response(null, { status: 429 })));
		const message = makeMessage();

		await expect(worker.email(message, ENV, {} as ExecutionContext)).rejects.toThrow(
			/temporarily unavailable \(429\)/
		);

		expect(message.setReject).not.toHaveBeenCalled();
	});

	it('throws for retry when fetch hits a network error', async () => {
		stubFetch(() => Promise.reject(new Error('network connection failed')));
		const message = makeMessage();

		await expect(worker.email(message, ENV, {} as ExecutionContext)).rejects.toThrow(
			/network connection failed/
		);

		expect(message.setReject).not.toHaveBeenCalled();
	});

	it.each([400, 413])('drops without retry or reject on malformed %i', async (status) => {
		stubFetch(() => Promise.resolve(new Response('bad request', { status })));
		const message = makeMessage();

		await expect(worker.email(message, ENV, {} as ExecutionContext)).resolves.toBeUndefined();

		expect(message.setReject).not.toHaveBeenCalled();
	});
});

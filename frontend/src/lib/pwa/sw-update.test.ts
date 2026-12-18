import { describe, expect, it, vi } from 'vitest';
import {
	SKIP_WAITING_MESSAGE_TYPE,
	handleSkipWaitingMessage,
	isSkipWaitingMessage,
	shouldBypassServiceWorkerFetch
} from './sw-update';

describe('isSkipWaitingMessage', () => {
	it('accepts only the SKIP_WAITING message shape', () => {
		expect(isSkipWaitingMessage({ type: SKIP_WAITING_MESSAGE_TYPE })).toBe(true);
	});

	it('rejects unrelated payloads and primitives', () => {
		expect(isSkipWaitingMessage({ type: 'OTHER' })).toBe(false);
		expect(isSkipWaitingMessage({})).toBe(false);
		expect(isSkipWaitingMessage(null)).toBe(false);
		expect(isSkipWaitingMessage(undefined)).toBe(false);
		expect(isSkipWaitingMessage('SKIP_WAITING')).toBe(false);
		expect(isSkipWaitingMessage(42)).toBe(false);
	});
});

describe('handleSkipWaitingMessage', () => {
	it('calls skipWaiting and reports the message as consumed', () => {
		const skipWaiting = vi.fn();
		const handled = handleSkipWaitingMessage({ data: { type: SKIP_WAITING_MESSAGE_TYPE } }, skipWaiting);
		expect(handled).toBe(true);
		expect(skipWaiting).toHaveBeenCalledTimes(1);
	});

	it('ignores unrelated messages without calling skipWaiting', () => {
		const skipWaiting = vi.fn();
		expect(handleSkipWaitingMessage({ data: { type: 'SYNC_TRANSACTIONS_REQUESTED' } }, skipWaiting)).toBe(false);
		expect(handleSkipWaitingMessage({}, skipWaiting)).toBe(false);
		expect(handleSkipWaitingMessage({ data: null }, skipWaiting)).toBe(false);
		expect(skipWaiting).not.toHaveBeenCalled();
	});

	it('swallows a rejected skipWaiting promise so the worker stays responsive', async () => {
		const skipWaiting = vi.fn().mockRejectedValue(new Error('activation failed'));
		const handled = handleSkipWaitingMessage(
			{ data: { type: SKIP_WAITING_MESSAGE_TYPE } },
			skipWaiting
		);
		expect(handled).toBe(true);
		// Let the swallowed rejection settle without an unhandled rejection error.
		await vi.waitFor(() => expect(skipWaiting).toHaveBeenCalled());
	});
});

describe('shouldBypassServiceWorkerFetch', () => {
	it('bypasses API and OIDC paths', () => {
		expect(shouldBypassServiceWorkerFetch('/api/v1/transactions')).toBe(true);
		expect(shouldBypassServiceWorkerFetch('/auth/silent-callback')).toBe(true);
	});

	it('bypasses the update manifest so it always reaches the network', () => {
		expect(shouldBypassServiceWorkerFetch('/version.json')).toBe(true);
		expect(shouldBypassServiceWorkerFetch('/_app/version.json')).toBe(true);
	});

	it('does not bypass /config.js (offline PWA fallback relies on it)', () => {
		expect(shouldBypassServiceWorkerFetch('/config.js')).toBe(false);
	});

	it('does not bypass app assets', () => {
		expect(shouldBypassServiceWorkerFetch('/')).toBe(false);
		expect(shouldBypassServiceWorkerFetch('/budget')).toBe(false);
		expect(shouldBypassServiceWorkerFetch('/_app/immutable/nodes/0.js')).toBe(false);
		expect(shouldBypassServiceWorkerFetch('/manifest.webmanifest')).toBe(false);
		expect(shouldBypassServiceWorkerFetch('/service-worker.js')).toBe(false);
	});
});
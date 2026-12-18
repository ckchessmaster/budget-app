export const SKIP_WAITING_MESSAGE_TYPE = 'SKIP_WAITING';

export interface SkipWaitingMessageLike {
	type?: unknown;
}

/**
 * True when a message event payload is the page's SKIP_WAITING request.
 */
export function isSkipWaitingMessage(data: unknown): boolean {
	if (typeof data !== 'object' || data === null) return false;
	return (data as SkipWaitingMessageLike).type === SKIP_WAITING_MESSAGE_TYPE;
}

/**
 * Handles a Service Worker `message` event: activates the waiting worker when the
 * page asked for it. Returns whether the message was consumed, so callers can
 * `event.waitUntil(...)` or ignore unrelated messages.
 */
export function handleSkipWaitingMessage(
	event: { data?: unknown },
	skipWaiting: () => Promise<void> | void
): boolean {
	if (!isSkipWaitingMessage(event.data)) return false;
	const result = skipWaiting();
	if (result && typeof (result as Promise<void>).then === 'function') {
		void (result as Promise<void>).catch(() => {
			// Activation failure is non-fatal here; the page's reload fallback fires.
		});
	}
	return true;
}

const BYPASS_FETCH_PREFIXES = ['/api/', '/auth/'];
const BYPASS_FETCH_EXACT = new Set(['/version.json', '/_app/version.json']);

/**
 * Paths the Service Worker must never intercept: API and OIDC traffic, plus the
 * update-check manifest (which must always reach the network so open tabs see a
 * fresh deployment). `/config.js` is intentionally NOT bypassed — the SW serves
 * it network-first with a cached fallback for offline PWA launches.
 */
export function shouldBypassServiceWorkerFetch(pathname: string): boolean {
	if (BYPASS_FETCH_EXACT.has(pathname)) return true;
	return BYPASS_FETCH_PREFIXES.some((prefix) => pathname.startsWith(prefix));
}
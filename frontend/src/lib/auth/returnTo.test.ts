import { beforeEach, describe, expect, it } from 'vitest';
import {
	AUTH_RETURN_TO_KEY,
	consumePendingReturnPath,
	sanitizeReturnPath,
	setPendingReturnPath
} from './returnTo';

describe('auth returnTo helper', () => {
	beforeEach(() => {
		window.sessionStorage.clear();
	});

	it('allows safe relative paths including query strings', () => {
		expect(sanitizeReturnPath('/budget')).toBe('/budget');
		expect(sanitizeReturnPath('/invite?token=abc&complete=1')).toBe('/invite?token=abc&complete=1');
		expect(sanitizeReturnPath('/settings#household')).toBe('/settings#household');
	});

	it('rejects open redirects, protocol-relative URLs, and callback loops', () => {
		for (const bad of [
			'',
			null,
			undefined,
			'https://evil.example.com/budget',
			'//evil.example.com/budget',
			'/\\evil.example.com',
			'/budget\r\nX-Inject: 1',
			'/auth/callback',
			'/auth/silent-callback',
			'/login?next=/budget'
		]) {
			expect(sanitizeReturnPath(bad)).toBe('/budget');
		}
	});

	it('persists and consumes the pending return path once', () => {
		setPendingReturnPath('/invite?token=tok-1&complete=1');
		expect(window.sessionStorage.getItem(AUTH_RETURN_TO_KEY)).toBe('/invite?token=tok-1&complete=1');
		expect(consumePendingReturnPath()).toBe('/invite?token=tok-1&complete=1');
		expect(window.sessionStorage.getItem(AUTH_RETURN_TO_KEY)).toBeNull();
		expect(consumePendingReturnPath()).toBe('/budget');
	});
});

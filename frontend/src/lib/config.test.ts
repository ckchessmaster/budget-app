import { describe, expect, it } from 'vitest';
import { formatAppVersion, getAppVersion } from './config';

describe('app version config helpers', () => {
	it('formats numeric semver values with a v prefix and preserves tags/dev', () => {
		expect(formatAppVersion('1.8.1')).toBe('v1.8.1');
		expect(formatAppVersion('v1.8.1')).toBe('v1.8.1');
		expect(formatAppVersion('sha-1234abc')).toBe('sha-1234abc');
		expect(formatAppVersion('')).toBe('dev');
	});

	it('prefers runtime __APP_CONFIG__.appVersion over compile-time fallback', () => {
		const prev = window.__APP_CONFIG__;
		window.__APP_CONFIG__ = { appVersion: '1.9.0' };
		try {
			expect(getAppVersion()).toBe('v1.9.0');
			window.__APP_CONFIG__ = {};
			expect(getAppVersion()).toMatch(/^v\d+\.\d+\.\d+/);
		} finally {
			window.__APP_CONFIG__ = prev;
		}
	});
});

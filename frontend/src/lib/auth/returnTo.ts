import { browser } from '$app/environment';

export const AUTH_RETURN_TO_KEY = 'budget_auth_return_to';
const DEFAULT_RETURN_PATH = '/budget';

/**
 * Validates that raw is a same-origin single-slash relative path safe for post-login
 * navigation. Rejects absolute URLs, protocol-relative URLs, backslashes, control
 * characters, and OIDC callback routes to prevent open redirects and loops.
 */
export function sanitizeReturnPath(raw: string | null | undefined): string {
	const value = (raw || '').trim();
	if (!value || !value.startsWith('/') || value.startsWith('//')) {
		return DEFAULT_RETURN_PATH;
	}
	if (/[\\\r\n]/.test(value)) {
		return DEFAULT_RETURN_PATH;
	}
	if (
		value.startsWith('/auth/callback') ||
		value.startsWith('/auth/silent-callback') ||
		value.startsWith('/login')
	) {
		return DEFAULT_RETURN_PATH;
	}
	try {
		const parsed = new URL(value, 'http://localhost');
		if (parsed.origin !== 'http://localhost') {
			return DEFAULT_RETURN_PATH;
		}
		return `${parsed.pathname}${parsed.search}${parsed.hash}`;
	} catch {
		return DEFAULT_RETURN_PATH;
	}
}

export function setPendingReturnPath(raw: string | null | undefined): void {
	if (!browser || typeof window === 'undefined' || !window.sessionStorage) return;
	const safe = sanitizeReturnPath(raw);
	window.sessionStorage.setItem(AUTH_RETURN_TO_KEY, safe);
}

export function consumePendingReturnPath(): string {
	if (!browser || typeof window === 'undefined' || !window.sessionStorage) {
		return DEFAULT_RETURN_PATH;
	}
	const stored = window.sessionStorage.getItem(AUTH_RETURN_TO_KEY);
	window.sessionStorage.removeItem(AUTH_RETURN_TO_KEY);
	return sanitizeReturnPath(stored);
}

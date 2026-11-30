import { browser } from '$app/environment';

export interface AppConfig {
	oidcAuthority: string;
	oidcClientId: string;
	apiBaseUrl: string;
	appVersion?: string;
}

declare global {
	interface Window {
		__APP_CONFIG__?: Partial<AppConfig>;
	}
}

export function formatAppVersion(raw?: string | null): string {
	const v = (raw ?? '').trim();
	if (!v) return 'dev';
	if (/^\d/.test(v)) return `v${v}`;
	return v;
}

export function getAppVersion(): string {
	const runtime = browser ? window.__APP_CONFIG__?.appVersion : undefined;
	if (runtime && runtime.trim() !== '') {
		return formatAppVersion(runtime);
	}
	const embedded = typeof __APP_VERSION__ !== 'undefined' ? __APP_VERSION__ : 'dev';
	return formatAppVersion(embedded);
}

export function getAppConfig(): AppConfig {
	const runtime = browser ? window.__APP_CONFIG__ : undefined;
	return {
		oidcAuthority: runtime?.oidcAuthority ?? 'http://localhost:5556/dex',
		oidcClientId: runtime?.oidcClientId ?? 'budget-app-client',
		apiBaseUrl: runtime?.apiBaseUrl ?? 'http://localhost:8080',
		appVersion: getAppVersion()
	};
}

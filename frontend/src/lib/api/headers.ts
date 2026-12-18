import { browser } from '$app/environment';
import { auth } from '$lib/stores/auth.svelte';

export const ACTIVE_WORKSPACE_STORAGE_KEY = 'budget_active_workspace_id';
export const PENDING_WORKSPACE_STORAGE_KEY = 'budget_pending_workspace_id';

let workspaceIdProvider: (() => string) | null = null;

/**
 * Registers an in-memory active workspace provider (called by WorkspaceStore) so API
 * helpers attach X-Workspace-ID without introducing circular imports.
 */
export function registerActiveWorkspaceProvider(provider: () => string): void {
	workspaceIdProvider = provider;
}

export function getActiveWorkspaceId(): string {
	if (workspaceIdProvider) {
		const provided = workspaceIdProvider().trim();
		if (provided) return provided;
	}
	if (browser && typeof window !== 'undefined' && window.localStorage) {
		return (window.localStorage.getItem(ACTIVE_WORKSPACE_STORAGE_KEY) || '').trim();
	}
	return '';
}

export interface AuthHeaderOptions {
	includeJson?: boolean;
	includeWorkspace?: boolean;
}

export async function buildAuthHeaders(opts: AuthHeaderOptions = {}): Promise<HeadersInit> {
	const { includeJson = true, includeWorkspace = true } = opts;
	const headers: Record<string, string> = {};
	if (includeJson) {
		headers['Content-Type'] = 'application/json';
	}
	const token = await auth.getValidToken();
	if (token) {
		headers['Authorization'] = `Bearer ${token}`;
	}
	if (includeWorkspace) {
		const workspaceId = getActiveWorkspaceId();
		if (workspaceId) {
			headers['X-Workspace-ID'] = workspaceId;
		}
	}
	return headers;
}

export interface AuthFetchOptions extends RequestInit {
	auth?: AuthHeaderOptions;
}

function toHeaderRecord(headers: HeadersInit | undefined): Record<string, string> {
	const record: Record<string, string> = {};
	if (!headers) return record;
	if (headers instanceof Headers) {
		headers.forEach((value, key) => {
			record[key] = value;
		});
		return record;
	}
	if (Array.isArray(headers)) {
		for (const [key, value] of headers) {
			record[key] = value;
		}
		return record;
	}
	return { ...headers };
}

function mergeHeaders(base: HeadersInit, extra?: HeadersInit): Record<string, string> {
	return { ...toHeaderRecord(base), ...toHeaderRecord(extra) };
}

/**
 * Fetches with fresh auth headers (awaiting any in-flight token renewal first)
 * and performs a single retry after forcing a silent renewal on HTTP 401.
 */
export async function authFetch(input: RequestInfo | URL, init: AuthFetchOptions = {}): Promise<Response> {
	const { auth: authOpts, headers: extraHeaders, ...fetchInit } = init;
	const firstHeaders = mergeHeaders(await buildAuthHeaders(authOpts), extraHeaders);
	const res = await fetch(input, { ...fetchInit, headers: firstHeaders });
	if (res.status !== 401) {
		return res;
	}

	const renewed = typeof auth.forceRenewToken === 'function' ? await auth.forceRenewToken() : null;
	if (!renewed) {
		return res;
	}

	const retryHeaders = mergeHeaders(await buildAuthHeaders(authOpts), extraHeaders);
	return fetch(input, { ...fetchInit, headers: retryHeaders });
}

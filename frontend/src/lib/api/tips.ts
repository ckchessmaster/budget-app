import { getAppConfig } from '$lib/config';
import { buildAuthHeaders } from '$lib/api/headers';

export interface TipsPreferencesResponse {
	disabled: boolean;
	dismissed: string[];
}

export interface UpdateTipsPreferencesPayload {
	dismiss_id?: string;
	disabled?: boolean;
	reset?: boolean;
}

export async function fetchTipsPreferences(): Promise<TipsPreferencesResponse> {
	const { apiBaseUrl } = getAppConfig();
	const headers = await buildAuthHeaders({ includeJson: false, includeWorkspace: false });
	const res = await fetch(`${apiBaseUrl}/api/v1/preferences/tips`, {
		method: 'GET',
		headers
	});
	if (!res.ok) {
		throw new Error(`Failed to load tips preferences (${res.status})`);
	}
	const data = (await res.json()) as Partial<TipsPreferencesResponse>;
	return {
		disabled: Boolean(data.disabled),
		dismissed: Array.isArray(data.dismissed) ? data.dismissed : []
	};
}

export async function updateTipsPreferences(
	payload: UpdateTipsPreferencesPayload
): Promise<TipsPreferencesResponse> {
	const { apiBaseUrl } = getAppConfig();
	const headers = await buildAuthHeaders({ includeJson: true, includeWorkspace: false });
	const res = await fetch(`${apiBaseUrl}/api/v1/preferences/tips`, {
		method: 'PATCH',
		headers,
		body: JSON.stringify(payload)
	});
	if (!res.ok) {
		throw new Error(`Failed to update tips preferences (${res.status})`);
	}
	const data = (await res.json()) as Partial<TipsPreferencesResponse>;
	return {
		disabled: Boolean(data.disabled),
		dismissed: Array.isArray(data.dismissed) ? data.dismissed : []
	};
}

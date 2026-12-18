import { getAppConfig } from '$lib/config';
import { authFetch } from '$lib/api/headers';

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
	const res = await authFetch(`${apiBaseUrl}/api/v1/preferences/tips`, {
		method: 'GET',
		auth: { includeJson: false, includeWorkspace: false }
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
	const res = await authFetch(`${apiBaseUrl}/api/v1/preferences/tips`, {
		method: 'PATCH',
		auth: { includeJson: true, includeWorkspace: false },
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

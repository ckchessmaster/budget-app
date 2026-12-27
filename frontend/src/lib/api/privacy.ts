import { getAppConfig } from '$lib/config';
import { authFetch } from './headers';
import { fetchWorkflowStatus } from './simplefin';
import type {
	CreatePrivacyCardPayload,
	PrivacyCard,
	PrivacyDeclinedNotice,
	PrivacyStatusResponse,
	UpdatePrivacyCardPayload
} from '$lib/types/privacy';

async function parseError(res: Response, fallback: string): Promise<Error> {
	const body = (await res.json().catch(() => ({}))) as { error?: string };
	return new Error(body.error || `${fallback} (${res.status})`);
}

/**
 * Polls a privacy sync workflow until it reaches a terminal state.
 *
 * Shared by the accounts page (initial sync after connect) and the Privacy.com
 * section (Sync Now) so both surface `last_error` the same way instead of
 * one caller silently swallowing a FAILED workflow.
 */
export async function pollPrivacyWorkflow(workflowId: string): Promise<void> {
	for (let i = 0; i < 20; i++) {
		const res = await fetchWorkflowStatus(workflowId);
		if (res.status === 'COMPLETED') return;
		if (res.status === 'FAILED') {
			throw new Error(res.last_error || 'Privacy.com sync workflow failed');
		}
		await new Promise((r) => setTimeout(r, 1000));
	}
}

export async function fetchPrivacyStatus(): Promise<PrivacyStatusResponse> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/privacy/status`, {
		auth: { includeJson: false }
	});
	if (!res.ok) throw await parseError(res, 'Failed to fetch Privacy.com status');
	return res.json();
}

export async function connectPrivacy(payload: {
	api_key: string;
	webhook_secret?: string;
	show_declined_in_catchup?: boolean;
}): Promise<PrivacyStatusResponse & { workflow_id?: string }> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/privacy/connect`, {
		method: 'POST',
		body: JSON.stringify(payload)
	});
	if (!res.ok) throw await parseError(res, 'Failed to connect Privacy.com');
	return res.json();
}

export async function updatePrivacySettings(payload: {
	is_enabled?: boolean;
	show_declined_in_catchup?: boolean;
	api_key?: string;
	webhook_secret?: string;
}): Promise<PrivacyStatusResponse> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/privacy/settings`, {
		method: 'PATCH',
		body: JSON.stringify(payload)
	});
	if (!res.ok) throw await parseError(res, 'Failed to update Privacy.com settings');
	return res.json();
}

export async function disconnectPrivacy(): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/privacy`, {
		method: 'DELETE',
		auth: { includeJson: false }
	});
	if (!res.ok) throw await parseError(res, 'Failed to disconnect Privacy.com');
}

export async function triggerPrivacySync(): Promise<{ workflow_id: string }> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/privacy/sync`, {
		method: 'POST',
		auth: { includeJson: false }
	});
	if (!res.ok) throw await parseError(res, 'Failed to start Privacy.com sync');
	return res.json();
}

export async function fetchPrivacyCards(includeClosed = false): Promise<PrivacyCard[]> {
	const { apiBaseUrl } = getAppConfig();
	const qs = includeClosed ? '?includeClosed=true' : '';
	const res = await authFetch(`${apiBaseUrl}/api/v1/privacy/cards${qs}`, {
		auth: { includeJson: false }
	});
	if (!res.ok) throw await parseError(res, 'Failed to fetch Privacy.com cards');
	const data = (await res.json()) as { cards?: PrivacyCard[] };
	return Array.isArray(data.cards) ? data.cards : [];
}

export async function createPrivacyCard(payload: CreatePrivacyCardPayload): Promise<PrivacyCard> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/privacy/cards`, {
		method: 'POST',
		body: JSON.stringify(payload)
	});
	if (!res.ok) throw await parseError(res, 'Failed to create Privacy.com card');
	return res.json();
}

export async function updatePrivacyCard(
	cardToken: string,
	payload: UpdatePrivacyCardPayload
): Promise<PrivacyCard> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(
		`${apiBaseUrl}/api/v1/privacy/cards/${encodeURIComponent(cardToken)}`,
		{
			method: 'PATCH',
			body: JSON.stringify(payload)
		}
	);
	if (!res.ok) throw await parseError(res, 'Failed to update Privacy.com card');
	return res.json();
}

export async function fetchPrivacyDeclined(): Promise<PrivacyDeclinedNotice[]> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/privacy/declined`, {
		auth: { includeJson: false }
	});
	if (!res.ok) return [];
	const data = (await res.json()) as { declined?: PrivacyDeclinedNotice[] };
	return Array.isArray(data.declined) ? data.declined : [];
}

export async function dismissPrivacyDeclined(id: string): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(
		`${apiBaseUrl}/api/v1/privacy/declined/${encodeURIComponent(id)}/dismiss`,
		{
			method: 'POST',
			auth: { includeJson: false }
		}
	);
	if (!res.ok) throw await parseError(res, 'Failed to dismiss declined notice');
}

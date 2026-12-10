import { getAppConfig } from '$lib/config';
import { buildAuthHeaders } from './headers';
import type { AccountItem } from '$lib/types/transaction';

export interface PlaidAccountView {
	id: string;
	plaid_account_id: string;
	budget_account_id: string | null;
	name: string;
	mask?: string | null;
	account_type: string;
	account_subtype: string;
	suggested_type: AccountItem['type'];
	current_balance?: string | null;
	available_balance?: string | null;
	iso_currency_code: string;
}

export interface PlaidItemView {
	id: string;
	plaid_item_id: string;
	institution_id: string;
	institution_name: string;
	status: 'active' | 'login_required' | 'revoked' | 'removed' | string;
	last_synced_at?: string | null;
	last_sync_status: string;
	last_sync_error?: string | null;
	created_at: string;
	accounts: PlaidAccountView[];
}

export interface PlaidStatusResponse {
	configured: boolean;
	env: string;
	is_demo: boolean;
	plaid_enabled: boolean;
	max_allowed_items: number;
	active_items_count: number;
	global_trial_mode: boolean;
	global_item_limit: number;
	global_lifetime_items_created: number;
	items: PlaidItemView[];
}

export interface LinkPlaidAccountMapping {
	plaid_account_id: string;
	budget_account_id?: string | null;
	replace_existing_feed?: boolean;
	cutover_date?: string | null;
	name: string;
	type: AccountItem['type'];
	card_mode?: 'PAY_IN_FULL' | 'DEBT_PAYDOWN';
}

export interface PlaidLinkDiagnosticPayload {
	event_type: 'EXIT' | 'EVENT';
	event_name?: string;
	link_session_id?: string;
	status?: string;
	institution_id?: string;
	institution_name?: string;
	error_type?: string;
	error_code?: string;
	error_message?: string;
	display_message?: string;
	mfa_type?: string;
	request_id?: string;
}

async function parseError(res: Response, fallback: string): Promise<Error> {
	const body = (await res.json().catch(() => ({}))) as { error?: string };
	return new Error(body.error || `${fallback} (${res.status})`);
}

export async function fetchPlaidStatus(): Promise<PlaidStatusResponse> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(`${apiBaseUrl}/api/v1/plaid/status`, {
		headers: await buildAuthHeaders({ includeJson: false })
	});
	if (!res.ok) {
		throw await parseError(res, 'Failed to fetch Plaid status');
	}
	return res.json();
}

export async function createPlaidLinkToken(itemId?: string): Promise<{
	link_token: string;
	expiration: string;
}> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(`${apiBaseUrl}/api/v1/plaid/link-token`, {
		method: 'POST',
		headers: await buildAuthHeaders(),
		body: JSON.stringify(itemId ? { item_id: itemId } : {})
	});
	if (!res.ok) {
		throw await parseError(res, 'Failed to create Plaid link token');
	}
	return res.json();
}

export async function exchangePlaidPublicToken(payload: {
	public_token: string;
	institution_id: string;
	institution_name: string;
}): Promise<{ item: PlaidItemView; accounts: PlaidAccountView[] }> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(`${apiBaseUrl}/api/v1/plaid/exchange`, {
		method: 'POST',
		headers: await buildAuthHeaders(),
		body: JSON.stringify(payload)
	});
	if (!res.ok) {
		throw await parseError(res, 'Failed to exchange Plaid public token');
	}
	return res.json();
}

export async function linkPlaidAccounts(
	itemId: string,
	accounts: LinkPlaidAccountMapping[],
	options?: { replace_existing_feed?: boolean; cutover_date?: string | null }
): Promise<{ workflow_id: string; status: string }> {
	const { apiBaseUrl } = getAppConfig();
	const body: Record<string, unknown> = { accounts };
	if (options?.replace_existing_feed) {
		body.replace_existing_feed = true;
	}
	if (options?.cutover_date) {
		body.cutover_date = options.cutover_date;
	}
	const res = await fetch(
		`${apiBaseUrl}/api/v1/plaid/items/${encodeURIComponent(itemId)}/link-accounts`,
		{
			method: 'POST',
			headers: await buildAuthHeaders(),
			body: JSON.stringify(body)
		}
	);
	if (!res.ok) {
		throw await parseError(res, 'Failed to link Plaid accounts');
	}
	return res.json();
}

export async function markPlaidItemReconnected(itemId: string): Promise<{
	workflow_id: string;
	status: string;
}> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(
		`${apiBaseUrl}/api/v1/plaid/items/${encodeURIComponent(itemId)}/reconnected`,
		{
			method: 'POST',
			headers: await buildAuthHeaders({ includeJson: false })
		}
	);
	if (!res.ok) {
		throw await parseError(res, 'Failed to mark Plaid item reconnected');
	}
	return res.json();
}

export async function syncPlaidItem(itemId: string): Promise<{
	workflow_id: string;
	status: string;
}> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(
		`${apiBaseUrl}/api/v1/plaid/items/${encodeURIComponent(itemId)}/sync`,
		{
			method: 'POST',
			headers: await buildAuthHeaders({ includeJson: false })
		}
	);
	if (!res.ok) {
		throw await parseError(res, 'Failed to sync Plaid item');
	}
	return res.json();
}

export async function removePlaidItem(itemId: string, force = false): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const qs = force ? '?force=true' : '';
	const res = await fetch(
		`${apiBaseUrl}/api/v1/plaid/items/${encodeURIComponent(itemId)}${qs}`,
		{
			method: 'DELETE',
			headers: await buildAuthHeaders({ includeJson: false })
		}
	);
	if (!res.ok) {
		throw await parseError(res, 'Failed to remove Plaid connection');
	}
}

export async function logPlaidLinkEvent(payload: PlaidLinkDiagnosticPayload): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	await fetch(`${apiBaseUrl}/api/v1/plaid/link-events`, {
		method: 'POST',
		headers: await buildAuthHeaders(),
		body: JSON.stringify(payload)
	});
}

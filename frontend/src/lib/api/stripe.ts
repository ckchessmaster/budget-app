import { getAppConfig } from '$lib/config';
import { buildAuthHeaders } from './headers';
import type { AccountItem } from '$lib/types/transaction';

export interface StripeAccountView {
	id: string;
	stripe_account_id: string;
	budget_account_id: string | null;
	institution_name: string;
	display_name: string;
	last4?: string | null;
	category: string;
	subcategory: string;
	suggested_type: AccountItem['type'];
	status: 'active' | 'upcoming_deactivation' | 'deactivated' | 'disconnected' | 'removed' | string;
	subscribed_transactions: boolean;
	last_synced_at?: string | null;
	last_sync_status: string;
	last_sync_error?: string | null;
	created_at: string;
}

export interface StripeInstitutionGroup {
	institution_name: string;
	status: string;
	accounts: StripeAccountView[];
}

export interface StripeStatusResponse {
	configured: boolean;
	is_demo: boolean;
	stripe_enabled: boolean;
	stripe_max_connections: number;
	active_institutions_count: number;
	institutions: StripeInstitutionGroup[];
	accounts: StripeAccountView[];
}

export interface StripeCompleteAccountPayload {
	id: string;
	institution_name: string;
	display_name: string;
	last4?: string | null;
	category: string;
	subcategory: string;
	status?: string;
}

export interface LinkStripeAccountMapping {
	stripe_account_id: string;
	budget_account_id?: string | null;
	replace_existing_feed?: boolean;
	cutover_date?: string | null;
	name: string;
	type: AccountItem['type'];
	card_mode?: 'PAY_IN_FULL' | 'DEBT_PAYDOWN';
}

async function parseError(res: Response, fallback: string): Promise<Error> {
	const body = (await res.json().catch(() => ({}))) as { error?: string };
	return new Error(body.error || `${fallback} (${res.status})`);
}

export async function fetchStripeStatus(): Promise<StripeStatusResponse> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(`${apiBaseUrl}/api/v1/stripe/status`, {
		headers: await buildAuthHeaders({ includeJson: false })
	});
	if (!res.ok) {
		throw await parseError(res, 'Failed to fetch Stripe status');
	}
	return res.json();
}

export async function createStripeSession(institutionName?: string): Promise<{
	client_secret: string;
	publishable_key: string;
}> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(`${apiBaseUrl}/api/v1/stripe/sessions`, {
		method: 'POST',
		headers: await buildAuthHeaders(),
		body: JSON.stringify(institutionName ? { institution_name: institutionName } : {})
	});
	if (!res.ok) {
		throw await parseError(res, 'Failed to create Stripe Financial Connections session');
	}
	return res.json();
}

export async function completeStripeLink(
	accounts: StripeCompleteAccountPayload[]
): Promise<{ accounts: StripeAccountView[]; workflow_ids?: string[] }> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(`${apiBaseUrl}/api/v1/stripe/complete-link`, {
		method: 'POST',
		headers: await buildAuthHeaders(),
		body: JSON.stringify({ accounts })
	});
	if (!res.ok) {
		throw await parseError(res, 'Failed to save linked Stripe accounts');
	}
	return res.json();
}

export async function linkStripeAccounts(
	accounts: LinkStripeAccountMapping[],
	options?: { replace_existing_feed?: boolean; cutover_date?: string | null }
): Promise<{ accounts: unknown[]; workflow_ids?: string[] }> {
	const { apiBaseUrl } = getAppConfig();
	const body: Record<string, unknown> = { accounts };
	if (options?.replace_existing_feed) {
		body.replace_existing_feed = true;
	}
	if (options?.cutover_date) {
		body.cutover_date = options.cutover_date;
	}
	const res = await fetch(`${apiBaseUrl}/api/v1/stripe/link-accounts`, {
		method: 'POST',
		headers: await buildAuthHeaders(),
		body: JSON.stringify(body)
	});
	if (!res.ok) {
		throw await parseError(res, 'Failed to link Stripe accounts');
	}
	return res.json();
}

export async function syncStripeAccount(accountId: string): Promise<{ workflow_id: string }> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(
		`${apiBaseUrl}/api/v1/stripe/accounts/${encodeURIComponent(accountId)}/sync`,
		{
			method: 'POST',
			headers: await buildAuthHeaders({ includeJson: false })
		}
	);
	if (!res.ok) {
		throw await parseError(res, 'Failed to sync Stripe account');
	}
	return res.json();
}

export async function removeStripeAccount(accountId: string, force = false): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const qs = force ? '?force=true' : '';
	const res = await fetch(
		`${apiBaseUrl}/api/v1/stripe/accounts/${encodeURIComponent(accountId)}${qs}`,
		{
			method: 'DELETE',
			headers: await buildAuthHeaders({ includeJson: false })
		}
	);
	if (!res.ok) {
		throw await parseError(res, 'Failed to remove Stripe connection');
	}
}

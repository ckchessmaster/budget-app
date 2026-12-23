import { getAppConfig } from '$lib/config';
import { authFetch } from './headers';
import { ApiError } from './workspaces';

export interface SignupValidateResponse {
	valid: boolean;
	expires_at: string;
	email?: string;
}

export interface SignupRedeemRequest {
	token: string;
	email: string;
	name: string;
	username: string;
}

export interface SignupRedeemResponse {
	setup_url: string;
}

export type PlatformInviteStatus = 'ACTIVE' | 'REDEEMED' | 'REVOKED' | 'EXPIRED';

export interface PlatformInvitation {
	id: string;
	label: string;
	recipient_email?: string;
	status: PlatformInviteStatus;
	expires_at: string;
	redeemed_by_email?: string;
	redeemed_at?: string;
	created_at: string;
	invite_url?: string;
	email_dispatched?: boolean;
}

export interface CreatePlatformInviteRequest {
	label?: string;
	expires_in_hours?: number;
	email?: string;
}

export interface PlatformUser {
	user_id: string;
	email: string;
	display_name: string;
	is_active: boolean;
	last_login_at?: string;
	created_at: string;
	owned_workspace_count: number;
	member_workspace_count: number;
}

export interface AdminWorkspaceOverview {
	workspace_id: string;
	workspace_name: string;
	created_at: string;
	member_count: number;
	owner_email: string;
	simplefin_last_synced_at?: string;
	simplefin_status: 'OK' | 'ERROR' | 'PENDING' | 'NOT_CONFIGURED' | string;
	simplefin_error?: string;
}

export interface DependencyHealth {
	status: string;
	latency_ms: number;
}

export interface StaleOrErroredSimpleFIN {
	workspace_id: string;
	workspace_name: string;
	status: string;
	last_synced_at?: string;
	error_summary?: string;
}

export interface BankProviderSummary {
	provider: 'simplefin' | 'plaid' | 'stripe' | string;
	configured: boolean;
	total_items: number;
	active_items: number;
	errored_items: number;
	stale_items: number;
}

export interface BankProviderIssue {
	provider: 'simplefin' | 'plaid' | 'stripe' | string;
	workspace_id: string;
	workspace_name: string;
	item_name: string;
	status: string;
	last_synced_at?: string;
	error_summary?: string;
}

export interface FailedWorkflowDetail {
	workflow_id: string;
	run_id: string;
	workflow_type: string;
	workspace_id?: string | null;
	workspace_name?: string | null;
	close_time: string;
	error_message: string;
}

export interface TaskQueueHealth {
	task_queue: string;
	workflow_pollers: number;
	activity_pollers: number;
}

export interface TemporalScheduleInfo {
	schedule_id: string;
	workflow_type: string;
	workspace_id?: string | null;
	workspace_name?: string | null;
	next_run_at?: string | null;
	last_run_at?: string | null;
	paused: boolean;
	orphaned: boolean;
}

export interface RouteLatencyStat {
	method: string;
	route: string;
	count: number;
	p95_ms: number;
	max_ms: number;
	error_5xx_count: number;
}

export interface APIMetricsSnapshot {
	window_minutes: number;
	total_requests: number;
	error_5xx_count: number;
	error_5xx_rate: number;
	p50_ms: number;
	p95_ms: number;
	p99_ms: number;
	slowest_routes: RouteLatencyStat[];
}

export interface PostgresPoolStats {
	acquired_conns: number;
	idle_conns: number;
	total_conns: number;
	max_conns: number;
	empty_acquire_count: number;
}

export interface PostgresTableStat {
	table_name: string;
	live_tuples: number;
	dead_tuples: number;
	dead_tuple_ratio: number;
	seq_scan: number;
	idx_scan: number;
	seq_scan_ratio: number;
	last_analyze_at?: string | null;
	stats_stale?: boolean;
	warning?: 'high_seq_scan' | 'high_dead_tuples' | string;
}

export interface PostgresHealth {
	pool: PostgresPoolStats;
	database_size_mb: number;
	cache_hit_ratio: number;
	stats_reset_at?: string | null;
	tables: PostgresTableStat[];
}

export interface RuntimeHealth {
	uptime_seconds: number;
	go_version: string;
	goroutines: number;
	heap_alloc_mb: number;
}

export interface IntegrationReadiness {
	simplefin: boolean;
	plaid: boolean;
	stripe: boolean;
	resend: boolean;
	web_push: boolean;
	receipts: boolean;
}

export interface AdminHealthResponse {
	status: 'ok' | 'degraded' | string;
	checked_at: string;
	dependencies: Record<string, DependencyHealth>;
	simplefin: {
		configured_workspaces: number;
		stale_or_errored: StaleOrErroredSimpleFIN[];
	};
	bank_providers?: {
		summaries: BankProviderSummary[];
		issues: BankProviderIssue[];
	};
	temporal_workflows_24h: {
		failed_bank_syncs: number;
		failed_plaid_syncs?: number;
		failed_stripe_syncs?: number;
		failed_receipt_workflows: number;
		failed_invite_emails?: number;
		other?: number;
	};
	recent_failed_workflows?: FailedWorkflowDetail[];
	task_queue?: TaskQueueHealth | null;
	schedules?: TemporalScheduleInfo[];
	outbound_email_24h: {
		sent: number;
		failed: number;
	};
	api_metrics?: APIMetricsSnapshot;
	postgres?: PostgresHealth;
	runtime?: RuntimeHealth;
	integrations?: IntegrationReadiness;
}

export interface AdminPlaidItem {
	id: string;
	workspace_id?: string;
	plaid_item_id: string;
	institution_id: string;
	institution_name: string;
	status: 'active' | 'login_required' | 'revoked' | 'removed' | string;
	last_synced_at?: string;
	last_sync_status: string;
	last_sync_error?: string;
	created_at: string;
	removed_at?: string;
}

export interface AdminPlaidWorkspaceRow {
	workspace_id: string;
	workspace_name: string;
	owner_email: string;
	plaid_enabled: boolean;
	max_allowed_items: number;
	active_items_count: number;
	items: AdminPlaidItem[];
}

export interface AdminPlaidOverview {
	configured: boolean;
	env: string;
	is_trial_mode: boolean;
	global_item_limit: number;
	active_items_count: number;
	lifetime_items_created: number;
	workspaces: AdminPlaidWorkspaceRow[];
}

export interface AdminStripeAccountRow {
	id: string;
	workspace_id: string;
	stripe_account_id: string;
	institution_name: string;
	display_name: string;
	last4?: string | null;
	category: string;
	subcategory: string;
	status: string;
	subscribed_transactions: boolean;
	last_synced_at?: string | null;
	last_sync_status: string;
	last_sync_error?: string | null;
	last_known_balance?: number | string | null;
	last_balance_as_of?: string | null;
	last_balance_refreshed_at?: string | null;
	created_at: string;
	removed_at?: string | null;
}

export interface AdminStripeBalanceRefreshResponse {
	status: 'refreshed' | 'pending';
	balance?: number | string;
	as_of?: string;
}

export interface AdminStripeWorkspaceRow {
	workspace_id: string;
	workspace_name: string;
	owner_email: string;
	stripe_enabled: boolean;
	stripe_max_connections: number;
	active_institutions_count: number;
	balance_refreshes_this_month: number;
	accounts: AdminStripeAccountRow[];
}

export interface AdminStripeMonthlyUsageRow {
	year_month: string;
	active_institutions_count: number;
	balance_refresh_count: number;
	estimated_institution_cost_usd: number;
	estimated_refresh_cost_usd: number;
	estimated_total_cost_usd: number;
}

export interface AdminStripeOverview {
	configured: boolean;
	active_institutions_count: number;
	balance_refreshes_this_month: number;
	estimated_institution_cost_usd: number;
	estimated_refresh_cost_usd: number;
	estimated_monthly_cost_usd: number;
	workspaces: AdminStripeWorkspaceRow[];
	monthly_history: AdminStripeMonthlyUsageRow[];
}

async function throwAdminApiError(res: Response, fallback: string): Promise<never> {
	const body = (await res.json().catch(() => ({}))) as { error?: string };
	const code = body.error || `${fallback} (${res.status})`;
	throw new ApiError(res.status, code, code);
}

export async function validatePlatformInvite(inviteToken: string): Promise<SignupValidateResponse> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(
		`${apiBaseUrl}/api/v1/signup/validate?invite=${encodeURIComponent(inviteToken)}`
	);
	if (!res.ok) {
		await throwAdminApiError(res, 'Invalid or expired invite');
	}
	return res.json();
}

export async function redeemPlatformInvite(
	payload: SignupRedeemRequest
): Promise<SignupRedeemResponse> {
	const { apiBaseUrl } = getAppConfig();
	const res = await fetch(`${apiBaseUrl}/api/v1/signup/redeem`, {
		method: 'POST',
		headers: { 'Content-Type': 'application/json' },
		body: JSON.stringify(payload)
	});
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to create account');
	}
	return res.json();
}

export async function fetchPlatformInvitations(): Promise<PlatformInvitation[]> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/admin/invitations`, { auth: { includeJson: false, includeWorkspace: false } });
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to load invitations');
	}
	return res.json();
}

export async function createPlatformInvitation(
	payload: CreatePlatformInviteRequest
): Promise<PlatformInvitation> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/admin/invitations`, {
		method: 'POST',
		auth: { includeWorkspace: false },
		body: JSON.stringify(payload)
	});
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to generate invitation');
	}
	return res.json();
}

export async function revokePlatformInvitation(id: string): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/admin/invitations/${encodeURIComponent(id)}`, {
		method: 'DELETE',
		auth: { includeJson: false, includeWorkspace: false },
	});
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to revoke invitation');
	}
}

export async function fetchPlatformUsers(): Promise<PlatformUser[]> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/admin/users`, { auth: { includeJson: false, includeWorkspace: false } });
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to load platform users');
	}
	return res.json();
}

export async function updatePlatformUserStatus(
	userId: string,
	isActive: boolean
): Promise<PlatformUser> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(
		`${apiBaseUrl}/api/v1/admin/users/${encodeURIComponent(userId)}/status`, {
			method: 'PATCH',
		auth: { includeWorkspace: false },
			body: JSON.stringify({ is_active: isActive })
		}
	);
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to update user status');
	}
	return res.json();
}

export async function deletePlatformUser(userId: string): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/admin/users/${encodeURIComponent(userId)}`, {
		method: 'DELETE',
		auth: { includeJson: false, includeWorkspace: false },
	});
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to delete user');
	}
}

export async function fetchAdminWorkspaces(): Promise<AdminWorkspaceOverview[]> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/admin/workspaces`, { auth: { includeJson: false, includeWorkspace: false } });
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to load workspace metadata');
	}
	return res.json();
}

export async function deleteAdminWorkspace(workspaceId: string): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(
		`${apiBaseUrl}/api/v1/admin/workspaces/${encodeURIComponent(workspaceId)}`, {
			method: 'DELETE',
		auth: { includeJson: false, includeWorkspace: false },
		}
	);
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to delete workspace');
	}
}

export async function fetchAdminHealth(): Promise<AdminHealthResponse> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/admin/health`, { auth: { includeJson: false, includeWorkspace: false } });
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to load system health');
	}
	return res.json();
}

export async function deleteAdminTemporalSchedule(scheduleId: string): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(
		`${apiBaseUrl}/api/v1/admin/health/schedules/${encodeURIComponent(scheduleId)}`, {
			method: 'DELETE',
		auth: { includeJson: false, includeWorkspace: false },
		}
	);
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to delete schedule');
	}
}

export async function fetchAdminPlaidOverview(): Promise<AdminPlaidOverview> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/admin/plaid/overview`, { auth: { includeJson: false, includeWorkspace: false } });
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to load Plaid overview');
	}
	return res.json();
}

export async function updateAdminPlaidSettings(payload: {
	is_trial_mode: boolean;
	global_item_limit: number;
}): Promise<{ is_trial_mode: boolean; global_item_limit: number }> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/admin/plaid/settings`, {
		method: 'PUT',
		auth: { includeWorkspace: false },
		body: JSON.stringify(payload)
	});
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to update Plaid settings');
	}
	return res.json();
}

export async function updateAdminWorkspacePlaidQuota(
	workspaceId: string,
	payload: { plaid_enabled: boolean; max_allowed_items: number }
): Promise<{ workspace_id: string; plaid_enabled: boolean; max_allowed_items: number }> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(
		`${apiBaseUrl}/api/v1/admin/plaid/workspaces/${encodeURIComponent(workspaceId)}/quota`, {
			method: 'PUT',
		auth: { includeWorkspace: false },
			body: JSON.stringify(payload)
		}
	);
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to update workspace Plaid quota');
	}
	return res.json();
}

export async function revokeAdminPlaidItem(itemId: string): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(
		`${apiBaseUrl}/api/v1/admin/plaid/items/${encodeURIComponent(itemId)}`,
		{
			method: 'DELETE',
			auth: { includeJson: false, includeWorkspace: false }
		}
	);
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to revoke Plaid item');
	}
}

export async function fetchAdminStripeOverview(): Promise<AdminStripeOverview> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/admin/stripe/overview`, { auth: { includeJson: false, includeWorkspace: false } });
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to load Stripe overview');
	}
	return res.json();
}

export async function updateAdminWorkspaceStripeQuota(
	workspaceId: string,
	payload: { stripe_enabled: boolean; stripe_max_connections: number }
): Promise<{
	workspace_id: string;
	stripe_enabled: boolean;
	stripe_max_connections: number;
}> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(
		`${apiBaseUrl}/api/v1/admin/stripe/workspaces/${encodeURIComponent(workspaceId)}/quota`, {
			method: 'PUT',
		auth: { includeWorkspace: false },
			body: JSON.stringify(payload)
		}
	);
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to update workspace Stripe quota');
	}
	return res.json();
}

export async function disconnectAdminStripeAccount(
	accountId: string,
	force = false
): Promise<void> {
	const { apiBaseUrl } = getAppConfig();
	const qs = force ? '?force=true' : '';
	const res = await authFetch(
		`${apiBaseUrl}/api/v1/admin/stripe/accounts/${encodeURIComponent(accountId)}${qs}`,
		{
			method: 'DELETE',
			auth: { includeJson: false, includeWorkspace: false }
		}
	);
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to disconnect Stripe account');
	}
}

export async function refreshAdminStripeAccountBalance(
	accountId: string
): Promise<AdminStripeBalanceRefreshResponse> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(
		`${apiBaseUrl}/api/v1/admin/stripe/accounts/${encodeURIComponent(accountId)}/refresh-balance`,
		{
			method: 'POST',
			auth: { includeJson: false, includeWorkspace: false }
		}
	);
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to refresh Stripe account balance');
	}
	return res.json();
}

export interface ReceiptVisionSettings {
	enabled: boolean;
	base_url: string;
	model: string;
	has_api_key: boolean;
	timeout_seconds: number;
	updated_at?: string | null;
}

export interface ReceiptVisionTestResult {
	ok: boolean;
	status_code?: number | null;
	model_found: boolean;
	models?: string[];
	error?: string;
}

export async function fetchAdminReceiptVisionSettings(): Promise<ReceiptVisionSettings> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/admin/receipt-vision`, {
		auth: { includeJson: false, includeWorkspace: false }
	});
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to load receipt vision settings');
	}
	return res.json();
}

export async function updateAdminReceiptVisionSettings(payload: {
	enabled: boolean;
	base_url: string;
	model: string;
	api_key?: string;
	clear_api_key?: boolean;
	timeout_seconds: number;
}): Promise<ReceiptVisionSettings> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/admin/receipt-vision`, {
		method: 'PUT',
		auth: { includeWorkspace: false },
		body: JSON.stringify(payload)
	});
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to update receipt vision settings');
	}
	return res.json();
}

export async function testAdminReceiptVision(payload: {
	base_url?: string;
	model?: string;
	api_key?: string;
}): Promise<ReceiptVisionTestResult> {
	const { apiBaseUrl } = getAppConfig();
	const res = await authFetch(`${apiBaseUrl}/api/v1/admin/receipt-vision/test`, {
		method: 'POST',
		auth: { includeWorkspace: false },
		body: JSON.stringify(payload)
	});
	if (!res.ok) {
		await throwAdminApiError(res, 'Failed to test receipt vision endpoint');
	}
	return res.json();
}

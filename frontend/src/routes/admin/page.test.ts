import { fireEvent, render, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const {
	gotoMock,
	authState,
	fetchInvitesMock,
	createInviteMock,
	revokeInviteMock,
	fetchUsersMock,
	updateStatusMock,
	deleteUserMock,
	fetchWorkspacesMock,
	deleteWorkspaceMock,
	fetchHealthMock,
	fetchPlaidOverviewMock,
	updatePlaidQuotaMock,
	revokePlaidItemMock,
	deleteScheduleMock,
	fetchStripeOverviewMock,
	refreshStripeBalanceMock,
	fetchReceiptVisionMock,
	updateReceiptVisionMock,
	testReceiptVisionMock
} = vi.hoisted(() => ({
	gotoMock: vi.fn(),
	authState: {
		isAuthenticated: true,
		isPlatformAdmin: true,
		user: { id: 'admin-1', email: 'admin@dev.local', groups: ['budget-admins'] },
		ready: vi.fn().mockResolvedValue(undefined),
		ensureServerIdentity: vi.fn().mockResolvedValue(undefined)
	},
	fetchInvitesMock: vi.fn(),
	createInviteMock: vi.fn(),
	revokeInviteMock: vi.fn(),
	fetchUsersMock: vi.fn(),
	updateStatusMock: vi.fn(),
	deleteUserMock: vi.fn(),
	fetchWorkspacesMock: vi.fn(),
	deleteWorkspaceMock: vi.fn(),
	fetchHealthMock: vi.fn(),
	fetchPlaidOverviewMock: vi.fn(),
	updatePlaidQuotaMock: vi.fn(),
	revokePlaidItemMock: vi.fn(),
	deleteScheduleMock: vi.fn(),
	fetchStripeOverviewMock: vi.fn(),
	refreshStripeBalanceMock: vi.fn(),
	fetchReceiptVisionMock: vi.fn(),
	updateReceiptVisionMock: vi.fn(),
	testReceiptVisionMock: vi.fn()
}));

vi.mock('$app/navigation', () => ({ goto: gotoMock }));
vi.mock('$lib/stores/auth.svelte', () => ({ auth: authState }));
vi.mock('$lib/api/admin', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/admin')>('$lib/api/admin');
	return {
		...actual,
		fetchPlatformInvitations: (...args: unknown[]) => fetchInvitesMock(...args),
		createPlatformInvitation: (...args: unknown[]) => createInviteMock(...args),
		revokePlatformInvitation: (...args: unknown[]) => revokeInviteMock(...args),
		fetchPlatformUsers: (...args: unknown[]) => fetchUsersMock(...args),
		updatePlatformUserStatus: (...args: unknown[]) => updateStatusMock(...args),
		deletePlatformUser: (...args: unknown[]) => deleteUserMock(...args),
		fetchAdminWorkspaces: (...args: unknown[]) => fetchWorkspacesMock(...args),
		deleteAdminWorkspace: (...args: unknown[]) => deleteWorkspaceMock(...args),
		fetchAdminHealth: (...args: unknown[]) => fetchHealthMock(...args),
		fetchAdminPlaidOverview: (...args: unknown[]) => fetchPlaidOverviewMock(...args),
		updateAdminWorkspacePlaidQuota: (...args: unknown[]) => updatePlaidQuotaMock(...args),
		revokeAdminPlaidItem: (...args: unknown[]) => revokePlaidItemMock(...args),
		deleteAdminTemporalSchedule: (...args: unknown[]) => deleteScheduleMock(...args),
		fetchAdminStripeOverview: (...args: unknown[]) => fetchStripeOverviewMock(...args),
		refreshAdminStripeAccountBalance: (...args: unknown[]) => refreshStripeBalanceMock(...args),
		fetchAdminReceiptVisionSettings: (...args: unknown[]) => fetchReceiptVisionMock(...args),
		updateAdminReceiptVisionSettings: (...args: unknown[]) => updateReceiptVisionMock(...args),
		testAdminReceiptVision: (...args: unknown[]) => testReceiptVisionMock(...args)
	};
});

import { ApiError } from '$lib/api/workspaces';

import AdminLayout from './+layout.svelte';
import AdminPage from './+page.svelte';

describe('/admin layout and dashboard', () => {
	beforeEach(() => {
		vi.clearAllMocks();
		authState.isAuthenticated = true;
		authState.isPlatformAdmin = true;

		HTMLDialogElement.prototype.showModal = vi.fn(function (this: HTMLDialogElement) {
			this.setAttribute('open', '');
		});
		HTMLDialogElement.prototype.close = vi.fn(function (this: HTMLDialogElement) {
			this.removeAttribute('open');
		});

		fetchInvitesMock.mockResolvedValue([
			{
				id: 'inv-1',
				label: 'For Mike',
				status: 'ACTIVE',
				expires_at: new Date(Date.now() + 86400_000).toISOString(),
				created_at: new Date().toISOString()
			}
		]);
		fetchUsersMock.mockResolvedValue([
			{
				user_id: 'admin-1',
				email: 'admin@dev.local',
				display_name: 'Admin',
				is_active: true,
				created_at: new Date().toISOString(),
				owned_workspace_count: 1,
				member_workspace_count: 0
			},
			{
				user_id: 'friend-1',
				email: 'mike@example.com',
				display_name: 'Mike',
				is_active: true,
				created_at: new Date().toISOString(),
				owned_workspace_count: 1,
				member_workspace_count: 1
			}
		]);
		fetchWorkspacesMock.mockResolvedValue([
			{
				workspace_id: 'ws-1',
				workspace_name: "Mike's Budget",
				created_at: new Date().toISOString(),
				member_count: 1,
				owner_email: 'mike@example.com',
				simplefin_status: 'OK'
			}
		]);
		fetchHealthMock.mockResolvedValue({
			status: 'ok',
			checked_at: new Date().toISOString(),
			dependencies: {
				postgres: { status: 'ok', latency_ms: 2 },
				temporal: { status: 'ok', latency_ms: 4 }
			},
			simplefin: {
				configured_workspaces: 1,
				stale_or_errored: []
			},
			temporal_workflows_24h: {
				failed_bank_syncs: 0,
				failed_receipt_workflows: 0,
				failed_invite_emails: 0
			},
			outbound_email_24h: {
				sent: 2,
				failed: 0
			}
		});
		fetchPlaidOverviewMock.mockResolvedValue({
			configured: true,
			env: 'sandbox',
			is_trial_mode: true,
			global_item_limit: 10,
			active_items_count: 2,
			lifetime_items_created: 8,
			workspaces: [
				{
					workspace_id: 'ws-1',
					workspace_name: "Mike's Budget",
					owner_email: 'mike@example.com',
					plaid_enabled: false,
					max_allowed_items: 2,
					active_items_count: 1,
					items: [
						{
							id: 'plaid-it-1',
							workspace_id: 'ws-1',
							plaid_item_id: 'item-1',
							institution_id: 'ins_venmo',
							institution_name: 'Venmo - Personal',
							status: 'active',
							last_sync_status: 'OK',
							created_at: new Date().toISOString()
						}
					]
				}
			]
		});
		fetchReceiptVisionMock.mockResolvedValue({
			enabled: false,
			base_url: '',
			model: '',
			has_api_key: false,
			timeout_seconds: 60
		});
		fetchStripeOverviewMock.mockResolvedValue({
			configured: false,
			active_institutions_count: 0,
			balance_refreshes_this_month: 0,
			estimated_institution_cost_usd: 0,
			estimated_refresh_cost_usd: 0,
			estimated_monthly_cost_usd: 0,
			workspaces: [],
			monthly_history: []
		});
	});

	it('redirects non-admins away from /admin layout', async () => {
		authState.isPlatformAdmin = false;
		render(AdminLayout, {
			props: {
				children: (() => {}) as unknown as import('svelte').Snippet
			}
		});
		await waitFor(() => {
			expect(gotoMock).toHaveBeenCalledWith('/');
		});
	});

	it('creates invite, shows copy modal, revokes invite, and toggles/deletes users', async () => {
		createInviteMock.mockResolvedValue({
			id: 'inv-2',
			label: 'For Sarah',
			status: 'ACTIVE',
			expires_at: new Date(Date.now() + 86400_000).toISOString(),
			created_at: new Date().toISOString(),
			invite_url: 'http://localhost:5173/signup?invite=secret-tok-2'
		});
		revokeInviteMock.mockResolvedValue(undefined);
		updateStatusMock.mockResolvedValue({
			user_id: 'friend-1',
			email: 'mike@example.com',
			display_name: 'Mike',
			is_active: false,
			created_at: new Date().toISOString(),
			owned_workspace_count: 1,
			member_workspace_count: 1
		});
		deleteUserMock.mockResolvedValue(undefined);

		const { getByLabelText, getByTestId, getByText } = render(AdminPage);
		await waitFor(() => {
			expect(getByTestId('invite-row-inv-1')).toBeTruthy();
		});

		await fireEvent.input(getByLabelText('Label (optional)'), { target: { value: 'For Sarah' } });
		await fireEvent.submit(getByTestId('generate-invite-btn').closest('form')!);

		await waitFor(() => {
			expect(getByTestId('generated-invite-url').textContent).toContain('secret-tok-2');
		});

		await fireEvent.click(getByTestId('revoke-invite-inv-1'));
		await waitFor(() => {
			expect(revokeInviteMock).toHaveBeenCalledWith('inv-1');
		});

		// Switch to Users & Workspaces tab
		await fireEvent.click(getByTestId('admin-tab-users'));
		await fireEvent.click(getByTestId('toggle-user-friend-1'));
		await waitFor(() => {
			expect(updateStatusMock).toHaveBeenCalledWith('friend-1', false);
		});

		await fireEvent.click(getByTestId('delete-user-friend-1'));
		await fireEvent.input(getByTestId('confirm-delete-email-input'), {
			target: { value: 'mike@example.com' }
		});
		await fireEvent.submit(getByTestId('confirm-delete-user-btn').closest('form')!);
		await waitFor(() => {
			expect(deleteUserMock).toHaveBeenCalledWith('friend-1');
		});

		// Switch to System Health tab
		await fireEvent.click(getByTestId('admin-tab-health'));
		expect(getByTestId('health-overall-status').textContent?.trim().toLowerCase()).toBe('ok');
		expect(getByText('2 sent / 0 failed')).toBeTruthy();
	});

	it('filters invitations by status, defaulting to Active', async () => {
		const now = Date.now();
		fetchInvitesMock.mockResolvedValue([
			{
				id: 'inv-active',
				label: 'Will',
				status: 'ACTIVE',
				expires_at: new Date(now + 86400_000).toISOString(),
				created_at: new Date(now).toISOString()
			},
			{
				id: 'inv-active-2',
				label: 'Christian',
				status: 'ACTIVE',
				expires_at: new Date(now + 86400_000).toISOString(),
				created_at: new Date(now).toISOString()
			},
			{
				id: 'inv-revoked',
				label: 'Tita',
				status: 'REVOKED',
				expires_at: new Date(now + 86400_000).toISOString(),
				created_at: new Date(now).toISOString()
			},
			{
				id: 'inv-redeemed',
				label: 'Test',
				status: 'REDEEMED',
				recipient_email: 'ck@example.com',
				redeemed_at: new Date(now - 86400_000).toISOString(),
				redeemed_by_email: 'ck@example.com',
				expires_at: new Date(now + 86400_000).toISOString(),
				created_at: new Date(now).toISOString()
			}
		]);

		const { getByTestId, getByText, queryByTestId } = render(AdminPage);
		await waitFor(() => {
			expect(getByTestId('invite-row-inv-active')).toBeTruthy();
		});

		// Default filter shows only ACTIVE rows.
		expect(getByTestId('invite-row-inv-active-2')).toBeTruthy();
		expect(queryByTestId('invite-row-inv-revoked')).toBeNull();
		expect(queryByTestId('invite-row-inv-redeemed')).toBeNull();
		expect(getByTestId('invite-count').textContent?.trim()).toBe('2 of 4 shown');
		expect(getByTestId('invite-filter-active').getAttribute('aria-pressed')).toBe('true');
		expect(getByTestId('invite-filter-active').textContent?.trim()).toBe('Active (2)');
		expect(getByTestId('invite-filter-expired').textContent?.trim()).toBe('Expired (0)');

		// All chip reveals every row and restores the total counter.
		await fireEvent.click(getByTestId('invite-filter-all'));
		await waitFor(() => {
			expect(getByTestId('invite-row-inv-revoked')).toBeTruthy();
			expect(getByTestId('invite-row-inv-redeemed')).toBeTruthy();
		});
		expect(getByTestId('invite-count').textContent?.trim()).toBe('4 total');

		// Revoked chip shows only revoked rows.
		await fireEvent.click(getByTestId('invite-filter-revoked'));
		await waitFor(() => {
			expect(queryByTestId('invite-row-inv-active')).toBeNull();
			expect(queryByTestId('invite-row-inv-active-2')).toBeNull();
		});
		expect(getByTestId('invite-row-inv-revoked')).toBeTruthy();
		expect(getByTestId('invite-count').textContent?.trim()).toBe('1 of 4 shown');

		// A filter with no matches gets its own empty-state message.
		await fireEvent.click(getByTestId('invite-filter-expired'));
		await waitFor(() => {
			expect(queryByTestId('invite-row-inv-revoked')).toBeNull();
		});
		expect(getByText('No expired invitations.')).toBeTruthy();
		expect(getByTestId('invite-count').textContent?.trim()).toBe('0 of 4 shown');
	});

	it('deletes a workspace after confirming its name', async () => {
		deleteWorkspaceMock.mockResolvedValue(undefined);

		const { getByTestId, queryByTestId } = render(AdminPage);
		await waitFor(() => {
			expect(getByTestId('admin-tab-users')).toBeTruthy();
		});

		await fireEvent.click(getByTestId('admin-tab-users'));
		await waitFor(() => {
			expect(getByTestId('delete-workspace-ws-1')).toBeTruthy();
		});

		await fireEvent.click(getByTestId('delete-workspace-ws-1'));
		await fireEvent.input(getByTestId('confirm-delete-workspace-name-input'), {
			target: { value: "Mike's Budget" }
		});
		await fireEvent.submit(getByTestId('confirm-delete-workspace-btn').closest('form')!);

		await waitFor(() => {
			expect(deleteWorkspaceMock).toHaveBeenCalledWith('ws-1');
			expect(queryByTestId('delete-workspace-ws-1')).toBeNull();
		});
	});

	it('renders Plaid tab usage warning, toggles workspace quota, and revokes an item', async () => {
		updatePlaidQuotaMock.mockResolvedValue({
			workspace_id: 'ws-1',
			plaid_enabled: true,
			max_allowed_items: 2
		});
		revokePlaidItemMock.mockResolvedValue(undefined);

		const { getByTestId, getByText } = render(AdminPage);
		await waitFor(() => {
			expect(getByTestId('admin-system-version').textContent?.trim()).toMatch(/^v\d+\.\d+\.\d+/);
			expect(getByTestId('admin-tab-plaid')).toBeTruthy();
		});

		await fireEvent.click(getByTestId('admin-tab-plaid'));
		await waitFor(() => {
			expect(getByTestId('plaid-trial-warning-banner')).toBeTruthy();
			expect(getByTestId('plaid-lifetime-count').textContent?.trim()).toBe('8 / 10');
			expect(getByText('Click switch to enable access')).toBeTruthy();
		});

		await fireEvent.click(getByTestId('plaid-enable-toggle-ws-1'));
		await waitFor(() => {
			expect(updatePlaidQuotaMock).toHaveBeenCalledWith('ws-1', {
				plaid_enabled: true,
				max_allowed_items: 2
			});
		});

		await fireEvent.click(getByTestId('plaid-revoke-btn-plaid-it-1'));
		await fireEvent.click(getByTestId('confirm-revoke-plaid-btn'));
		await waitFor(() => {
			expect(revokePlaidItemMock).toHaveBeenCalledWith('plaid-it-1');
		});
	});

	it('renders expanded System Health panels and deletes orphaned schedules', async () => {
		fetchHealthMock.mockResolvedValue({
			status: 'degraded',
			checked_at: new Date().toISOString(),
			dependencies: {
				postgres: { status: 'ok', latency_ms: 3 },
				temporal: { status: 'ok', latency_ms: 5 }
			},
			simplefin: {
				configured_workspaces: 1,
				stale_or_errored: []
			},
			bank_providers: {
				summaries: [
					{ provider: 'simplefin', configured: true, total_items: 1, active_items: 1, errored_items: 0, stale_items: 0 },
					{ provider: 'plaid', configured: true, total_items: 1, active_items: 1, errored_items: 0, stale_items: 0 },
					{ provider: 'stripe', configured: true, total_items: 1, active_items: 0, errored_items: 1, stale_items: 0 }
				],
				issues: [
					{
						provider: 'stripe',
						workspace_id: 'ws-1',
						workspace_name: "Mike's Budget",
						item_name: 'VyStar (Checking)',
						status: 'deactivated',
						error_summary: 'Account deactivated'
					}
				]
			},
			temporal_workflows_24h: {
				failed_bank_syncs: 2,
				failed_receipt_workflows: 0,
				failed_invite_emails: 0
			},
			recent_failed_workflows: [
				{
					workflow_id: 'bank-sync-bb2ffcc5-0000-0000-0000-000000000000',
					run_id: 'run-1',
					workflow_type: 'BankSyncWorkflow',
					workspace_id: 'bb2ffcc5-0000-0000-0000-000000000000',
					workspace_name: null,
					close_time: new Date().toISOString(),
					error_message: 'failed to resolve active workspace_id: no rows in result set'
				}
			],
			task_queue: {
				task_queue: 'budget-sync-queue',
				workflow_pollers: 2,
				activity_pollers: 2
			},
			schedules: [
				{
					schedule_id: 'bank-sync-bb2ffcc5-0000-0000-0000-000000000000',
					workflow_type: 'BankSyncWorkflow',
					workspace_id: 'bb2ffcc5-0000-0000-0000-000000000000',
					workspace_name: null,
					paused: false,
					orphaned: true
				}
			],
			outbound_email_24h: { sent: 1, failed: 0 },
			api_metrics: {
				window_minutes: 15,
				total_requests: 100,
				error_5xx_count: 0,
				error_5xx_rate: 0,
				p50_ms: 12,
				p95_ms: 210,
				p99_ms: 420,
				slowest_routes: [
					{
						method: 'GET',
						route: '/api/v1/insights/balance-sheet',
						count: 15,
						p95_ms: 210,
						max_ms: 420,
						error_5xx_count: 0
					}
				]
			},
			postgres: {
				pool: { acquired_conns: 2, idle_conns: 3, total_conns: 5, max_conns: 25, empty_acquire_count: 0 },
				database_size_mb: 48.2,
				cache_hit_ratio: 0.9985,
				stats_reset_at: '2026-12-20T04:00:00Z',
				tables: [
					{
						table_name: 'transactions',
						live_tuples: 5200,
						dead_tuples: 10,
						dead_tuple_ratio: 0.002,
						seq_scan: 1200,
						idx_scan: 400,
						seq_scan_ratio: 0.75,
						last_analyze_at: null,
						stats_stale: true,
						warning: 'high_seq_scan'
					},
					{
						table_name: 'workspaces',
						live_tuples: 12,
						dead_tuples: 1,
						dead_tuple_ratio: 0.077,
						seq_scan: 991,
						idx_scan: 0,
						seq_scan_ratio: 1,
						last_analyze_at: '2026-12-22T03:00:00Z',
						stats_stale: false
					}
				]
			},
			runtime: {
				uptime_seconds: 3720,
				go_version: 'go1.27.3',
				goroutines: 34,
				heap_alloc_mb: 28.5
			},
			integrations: {
				simplefin: true,
				plaid: true,
				stripe: true,
				resend: true,
				web_push: false,
				receipts: true
			}
		});
		deleteScheduleMock.mockResolvedValue(undefined);

		const { getByTestId, getByText } = render(AdminPage);
		await waitFor(() => {
			expect(getByTestId('admin-tab-health')).toBeTruthy();
		});

		await fireEvent.click(getByTestId('admin-tab-health'));
		await waitFor(() => {
			expect(getByText('Recent Failed Workflows (24h)')).toBeTruthy();
			expect(getByText('Temporal Schedules')).toBeTruthy();
			expect(getByText('/api/v1/insights/balance-sheet')).toBeTruthy();
			expect(getByText('High Seq Scans')).toBeTruthy();
			expect(getByText('VyStar (Checking)')).toBeTruthy();
		});

		// Stale-stats visibility: Est. Rows header, Stats Stale badge, fallback banner,
		// and the warning badge still rendering alongside the stale marker.
		expect(getByText('Est. Rows')).toBeTruthy();
		expect(getByText('Stats Stale')).toBeTruthy();
		expect(document.body.textContent).toContain('pg_class.reltuples');
		expect(document.body.textContent).toContain('Stats reset');

		await fireEvent.click(getByTestId('delete-schedule-btn-bank-sync-bb2ffcc5-0000-0000-0000-000000000000'));
		await waitFor(() => {
			expect(deleteScheduleMock).toHaveBeenCalledWith('bank-sync-bb2ffcc5-0000-0000-0000-000000000000');
		});
	});

	it('maps stripe_balance_refresh_failed to an actionable message', async () => {
		fetchStripeOverviewMock.mockResolvedValue({
			configured: true,
			active_institutions_count: 1,
			balance_refreshes_this_month: 3,
			estimated_institution_cost_usd: 0.3,
			estimated_refresh_cost_usd: 0.3,
			estimated_monthly_cost_usd: 0.6,
			workspaces: [
				{
					workspace_id: 'ws-1',
					workspace_name: "Mike's Budget",
					owner_email: 'mike@example.com',
					stripe_enabled: true,
					stripe_max_connections: 2,
					active_institutions_count: 1,
					balance_refreshes_this_month: 3,
					accounts: [
						{
							id: 'fca-1',
							workspace_id: 'ws-1',
							stripe_account_id: 'fca_123',
							institution_name: 'VyStar',
							display_name: 'Checking',
							last4: '1234',
							category: 'cash',
							subcategory: 'checking',
							status: 'active',
							subscribed_transactions: true,
							last_sync_status: 'OK',
							created_at: new Date().toISOString()
						}
					]
				}
			],
			monthly_history: [
				{
					year_month: '2026-12',
					active_institutions_count: 1,
					balance_refresh_count: 3,
					estimated_institution_cost_usd: 0.3,
					estimated_refresh_cost_usd: 0.3,
					estimated_total_cost_usd: 0.6
				}
			]
		});
		refreshStripeBalanceMock.mockRejectedValue(
			new ApiError(502, 'stripe_balance_refresh_failed', 'stripe_balance_refresh_failed')
		);

		const { getByTestId, getByText } = render(AdminPage);
		await waitFor(() => {
			expect(getByTestId('admin-tab-stripe')).toBeTruthy();
		});

		await fireEvent.click(getByTestId('admin-tab-stripe'));
		await waitFor(() => {
			expect(getByTestId('stripe-refresh-balance-btn-fca-1')).toBeTruthy();
			expect(getByTestId('stripe-balance-refreshes-count').textContent?.trim()).toBe('3');
			expect(getByTestId('stripe-estimated-monthly-cost').textContent?.trim()).toBe('$0.60');
			expect(getByTestId('stripe-ws-refreshes-ws-1').textContent?.trim()).toBe('3');
			expect(getByTestId('stripe-history-row-2026-12')).toBeTruthy();
		});

		await fireEvent.click(getByTestId('stripe-refresh-balance-btn-fca-1'));
		await waitFor(() => {
			expect(
				getByText(/Stripe could not refresh the balance for VyStar · Checking/)
			).toBeTruthy();
		});
	});

	it('hides removed stripe accounts by default and reveals them via toggle', async () => {
		const now = new Date().toISOString();
		fetchStripeOverviewMock.mockResolvedValue({
			configured: true,
			active_institutions_count: 1,
			balance_refreshes_this_month: 0,
			estimated_institution_cost_usd: 0.3,
			estimated_refresh_cost_usd: 0,
			estimated_monthly_cost_usd: 0.3,
			workspaces: [
				{
					workspace_id: 'ws-1',
					workspace_name: "Mike's Budget",
					owner_email: 'mike@example.com',
					stripe_enabled: true,
					stripe_max_connections: 2,
					active_institutions_count: 1,
					balance_refreshes_this_month: 0,
					accounts: [
						{
							id: 'fca-active',
							workspace_id: 'ws-1',
							stripe_account_id: 'fca_active_123',
							institution_name: 'VyStar',
							display_name: 'Checking',
							last4: '1234',
							category: 'cash',
							subcategory: 'checking',
							status: 'active',
							subscribed_transactions: true,
							last_sync_status: 'OK',
							created_at: now
						},
						{
							id: 'fca-removed-1',
							workspace_id: 'ws-1',
							stripe_account_id: 'fca_removed_old',
							institution_name: 'VyStar',
							display_name: 'Old Checking',
							last4: '9999',
							category: 'cash',
							subcategory: 'checking',
							status: 'removed',
							subscribed_transactions: false,
							last_sync_status: 'ERROR',
							created_at: now,
							removed_at: now
						},
						{
							id: 'fca-removed-2',
							workspace_id: 'ws-1',
							stripe_account_id: 'fca_removed_old_2',
							institution_name: 'Chase',
							display_name: 'Savings',
							last4: '8888',
							category: 'cash',
							subcategory: 'savings',
							status: 'removed',
							subscribed_transactions: false,
							last_sync_status: 'ERROR',
							created_at: now,
							removed_at: now
						}
					]
				}
			],
			monthly_history: []
		});

		const { getByTestId, getByText, queryByTestId } = render(AdminPage);
		await waitFor(() => {
			expect(getByTestId('admin-tab-stripe')).toBeTruthy();
		});

		await fireEvent.click(getByTestId('admin-tab-stripe'));
		await waitFor(() => {
			expect(getByTestId('stripe-account-chip-fca-active')).toBeTruthy();
		});

		// Removed accounts are hidden by default.
		expect(queryByTestId('stripe-account-chip-fca-removed-1')).toBeNull();
		expect(queryByTestId('stripe-account-chip-fca-removed-2')).toBeNull();
		const toggle = getByTestId('stripe-toggle-removed-ws-1');
		expect(toggle.textContent?.trim()).toBe('Show 2 removed');

		// Revealing shows the removed chips and flips the label.
		await fireEvent.click(toggle);
		await waitFor(() => {
			expect(getByTestId('stripe-account-chip-fca-removed-1')).toBeTruthy();
			expect(getByTestId('stripe-account-chip-fca-removed-2')).toBeTruthy();
		});
		expect(getByTestId('stripe-toggle-removed-ws-1').textContent?.trim()).toBe('Hide removed');

		// Toggling again hides them.
		await fireEvent.click(getByTestId('stripe-toggle-removed-ws-1'));
		await waitFor(() => {
			expect(queryByTestId('stripe-account-chip-fca-removed-1')).toBeNull();
		});
		expect(getByText('VyStar · Checking')).toBeTruthy();
	});
	it('configures the global receipt vision endpoint from the Receipt Vision tab', async () => {
		fetchReceiptVisionMock.mockResolvedValue({
			enabled: false,
			base_url: 'https://vision.example.test/v1',
			model: 'qwen-vl-test',
			has_api_key: true,
			timeout_seconds: 45
		});
		updateReceiptVisionMock.mockResolvedValue({
			enabled: true,
			base_url: 'https://vision.example.test/v1',
			model: 'qwen-vl-test',
			has_api_key: true,
			timeout_seconds: 45
		});
		testReceiptVisionMock.mockResolvedValue({ ok: true, model_found: true });

		const { getByLabelText, getByTestId } = render(AdminPage);
		await waitFor(() => {
			expect(fetchReceiptVisionMock).toHaveBeenCalled();
		});

		await fireEvent.click(getByTestId('admin-tab-vision'));
		expect(getByTestId('admin-receipt-vision-card')).toBeTruthy();
		expect(getByTestId('vision-mode-badge').textContent).toContain('Vision Disabled');
		expect(getByTestId('vision-key-configured')).toBeTruthy();

		// Enable and save.
		await fireEvent.click(getByTestId('vision-enabled-toggle'));
		await fireEvent.submit(getByTestId('vision-save-btn').closest('form')!);
		await waitFor(() => {
			expect(updateReceiptVisionMock).toHaveBeenCalledWith({
				enabled: true,
				base_url: 'https://vision.example.test/v1',
				model: 'qwen-vl-test',
				timeout_seconds: 45
			});
		});
		expect(getByTestId('vision-banner').textContent).toContain('saved');

		// Test connection uses the form values (no new key typed → stored key reused server-side).
		await fireEvent.click(getByTestId('vision-test-btn'));
		await waitFor(() => {
			expect(testReceiptVisionMock).toHaveBeenCalledWith({
				base_url: 'https://vision.example.test/v1',
				model: 'qwen-vl-test'
			});
		});
		expect(getByTestId('vision-test-result').textContent).toContain('Endpoint reachable');
		expect(getByTestId('vision-test-result').textContent).toContain('model found');

		// Clearing the stored key sends clear_api_key instead of a new key.
		await fireEvent.click(getByTestId('vision-clear-key-toggle'));
		await fireEvent.submit(getByTestId('vision-save-btn').closest('form')!);
		await waitFor(() => {
			expect(updateReceiptVisionMock).toHaveBeenLastCalledWith({
				enabled: true,
				base_url: 'https://vision.example.test/v1',
				model: 'qwen-vl-test',
				timeout_seconds: 45,
				clear_api_key: true
			});
		});
	});

	it('raises the vision timeout ceiling to 300 seconds and saves it', async () => {
		fetchReceiptVisionMock.mockResolvedValue({
			enabled: false,
			base_url: 'https://vision.example.test/v1',
			model: 'qwen-vl-test',
			has_api_key: true,
			timeout_seconds: 60
		});
		updateReceiptVisionMock.mockResolvedValue({
			enabled: true,
			base_url: 'https://vision.example.test/v1',
			model: 'qwen-vl-test',
			has_api_key: true,
			timeout_seconds: 300
		});

		const { getByLabelText, getByTestId } = render(AdminPage);
		await waitFor(() => {
			expect(fetchReceiptVisionMock).toHaveBeenCalled();
		});

		await fireEvent.click(getByTestId('admin-tab-vision'));

		// The label and input advertise the new 5–300 ceiling.
		expect(getByLabelText('Timeout (seconds, 5–300)')).toBeTruthy();
		const timeoutInput = getByTestId('vision-timeout-input') as HTMLInputElement;
		expect(timeoutInput.getAttribute('max')).toBe('300');
		expect(timeoutInput.getAttribute('min')).toBe('5');

		await fireEvent.input(timeoutInput, { target: { value: '300' } });
		await fireEvent.click(getByTestId('vision-enabled-toggle'));
		await fireEvent.submit(getByTestId('vision-save-btn').closest('form')!);
		await waitFor(() => {
			expect(updateReceiptVisionMock).toHaveBeenCalledWith({
				enabled: true,
				base_url: 'https://vision.example.test/v1',
				model: 'qwen-vl-test',
				timeout_seconds: 300
			});
		});
	});

	it('populates the model dropdown after testing connection and supports custom model fallback', async () => {
		fetchReceiptVisionMock.mockResolvedValue({
			enabled: false,
			base_url: '',
			model: '',
			has_api_key: false,
			timeout_seconds: 60
		});
		testReceiptVisionMock.mockResolvedValue({
			ok: true,
			model_found: false,
			models: ['gpt-4o-mini', 'qwen2.5-vl']
		});
		updateReceiptVisionMock.mockResolvedValue({
			enabled: true,
			base_url: 'https://llm.example.test/v1',
			model: 'custom-vision-model',
			has_api_key: true,
			timeout_seconds: 60
		});

		const { getByTestId } = render(AdminPage);
		await waitFor(() => {
			expect(fetchReceiptVisionMock).toHaveBeenCalled();
		});

		await fireEvent.click(getByTestId('admin-tab-vision'));

		// Step 1: enter base URL and API key, then Test & Load Models.
		await fireEvent.input(getByTestId('vision-base-url-input'), {
			target: { value: 'https://llm.example.test/v1' }
		});
		await fireEvent.input(getByTestId('vision-api-key-input'), {
			target: { value: 'sk-test-123' }
		});
		await fireEvent.click(getByTestId('vision-test-btn'));

		await waitFor(() => {
			expect(testReceiptVisionMock).toHaveBeenCalledWith({
				base_url: 'https://llm.example.test/v1',
				model: '',
				api_key: 'sk-test-123'
			});
		});
		expect(getByTestId('vision-test-result').textContent).toContain('2 models loaded');

		// Step 2: model dropdown appears and auto-selects the first model.
		const select = getByTestId('vision-model-select') as HTMLSelectElement;
		expect(select.value).toBe('gpt-4o-mini');

		await fireEvent.change(select, { target: { value: 'qwen2.5-vl' } });
		expect(select.value).toBe('qwen2.5-vl');

		// Switching to Custom model ID… reveals the manual input.
		await fireEvent.change(select, { target: { value: '__custom__' } });
		const input = getByTestId('vision-model-input') as HTMLInputElement;
		await fireEvent.input(input, { target: { value: 'custom-vision-model' } });

		await fireEvent.click(getByTestId('vision-enabled-toggle'));
		await fireEvent.submit(getByTestId('vision-save-btn').closest('form')!);

		await waitFor(() => {
			expect(updateReceiptVisionMock).toHaveBeenCalledWith({
				enabled: true,
				base_url: 'https://llm.example.test/v1',
				model: 'custom-vision-model',
				timeout_seconds: 60,
				api_key: 'sk-test-123'
			});
		});
	});
});

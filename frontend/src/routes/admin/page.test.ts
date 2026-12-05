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
	revokePlaidItemMock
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
	revokePlaidItemMock: vi.fn()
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
		revokeAdminPlaidItem: (...args: unknown[]) => revokePlaidItemMock(...args)
	};
});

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
});

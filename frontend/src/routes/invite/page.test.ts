import { fireEvent, render, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const {
	previewMock,
	acceptMock,
	gotoMock,
	setPendingMock,
	setReturnPathMock,
	authState,
	workspaceState,
	demoState,
	pageState
} = vi.hoisted(() => ({
	previewMock: vi.fn(),
	acceptMock: vi.fn(),
	gotoMock: vi.fn(),
	setPendingMock: vi.fn(),
	setReturnPathMock: vi.fn(),
	authState: {
		isAuthenticated: false,
		ready: vi.fn().mockResolvedValue(undefined),
		login: vi.fn().mockResolvedValue(undefined),
		logout: vi.fn().mockResolvedValue(undefined)
	},
	workspaceState: {
		load: vi.fn().mockResolvedValue(undefined),
		resetOnLogout: vi.fn()
	},
	demoState: {
		dataVersion: 0,
		load: vi.fn().mockResolvedValue(undefined),
		resetOnLogout: vi.fn()
	},
	pageState: {
		url: new URL('http://localhost:5173/invite?token=raw-tok-123')
	}
}));

vi.mock('$app/navigation', () => ({ goto: gotoMock }));
vi.mock('$app/state', () => ({ page: pageState }));
vi.mock('$lib/auth/returnTo', () => ({
	setPendingReturnPath: setReturnPathMock
}));
vi.mock('$lib/stores/auth.svelte', () => ({ auth: authState }));
vi.mock('$lib/stores/demo.svelte', () => ({ demo: demoState }));
vi.mock('$lib/stores/workspace.svelte', () => ({
	workspace: workspaceState,
	setPendingJoinedWorkspace: setPendingMock
}));
vi.mock('$lib/api/workspaces', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/workspaces')>('$lib/api/workspaces');
	return {
		...actual,
		previewInvitation: (...args: unknown[]) => previewMock(...args),
		acceptInvitation: (...args: unknown[]) => acceptMock(...args)
	};
});

import { ApiError } from '$lib/api/workspaces';
import InvitePage from './+page.svelte';

describe('/invite page', () => {
	beforeEach(() => {
		vi.clearAllMocks();
		authState.isAuthenticated = false;
		pageState.url = new URL('http://localhost:5173/invite?token=raw-tok-123');
	});

	it('renders preview without name input and redirects net-new users to enrollment URL', async () => {
		previewMock.mockResolvedValue({
			workspace_name: 'Kingdon Household',
			email: 'new@example.com',
			role: 'member',
			status: 'PENDING',
			expires_at: new Date(Date.now() + 86400_000).toISOString(),
			email_mismatch: false
		});
		acceptMock.mockResolvedValue({
			workspace_id: 'ws-household',
			workspace_name: 'Kingdon Household',
			role: 'member',
			is_new_user: true,
			enrollment_required: true,
			redirect_url: 'https://auth.example.com/if/flow/budget-enrollment/?itoken=ak-1&next=%2Finvite'
		});

		const assignSpy = vi.fn();
		Object.defineProperty(window, 'location', {
			value: { ...window.location, assign: assignSpy },
			writable: true
		});

		const { getByTestId, queryByLabelText } = render(InvitePage);
		await waitFor(() => {
			expect(getByTestId('accept-invite-btn')).toBeTruthy();
		});
		expect(queryByLabelText('Your Name')).toBeNull();

		await fireEvent.click(getByTestId('accept-invite-btn'));
		await waitFor(() => {
			expect(acceptMock).toHaveBeenCalledWith('raw-tok-123', '');
			expect(assignSpy).toHaveBeenCalledWith(
				'https://auth.example.com/if/flow/budget-enrollment/?itoken=ak-1&next=%2Finvite'
			);
			expect(setPendingMock).not.toHaveBeenCalled();
		});
	});

	it('triggers login with return path when returning with complete=1 while unauthenticated', async () => {
		pageState.url = new URL('http://localhost:5173/invite?token=raw-tok-123&complete=1');
		authState.isAuthenticated = false;

		render(InvitePage);
		await waitFor(() => {
			expect(setReturnPathMock).toHaveBeenCalledWith('/invite?token=raw-tok-123&complete=1');
			expect(authState.login).toHaveBeenCalled();
		});
	});

	it('auto-completes invite membership when returning with complete=1 while authenticated', async () => {
		pageState.url = new URL('http://localhost:5173/invite?token=raw-tok-123&complete=1');
		authState.isAuthenticated = true;
		acceptMock.mockResolvedValue({
			workspace_id: 'ws-household',
			workspace_name: 'Kingdon Household',
			role: 'member',
			is_new_user: false,
			enrollment_required: false,
			redirect_url: 'http://localhost:5173/budget'
		});

		render(InvitePage);
		await waitFor(() => {
			expect(acceptMock).toHaveBeenCalledWith('raw-tok-123', '');
			expect(setPendingMock).toHaveBeenCalledWith('ws-household');
			expect(workspaceState.load).toHaveBeenCalled();
			expect(gotoMock).toHaveBeenCalledWith('/budget');
		});
	});

	it('renders preview and submits accept for existing user when signed in', async () => {
		authState.isAuthenticated = true;
		previewMock.mockResolvedValue({
			workspace_name: 'Kingdon Household',
			email: 'jane@example.com',
			role: 'member',
			status: 'PENDING',
			expires_at: new Date(Date.now() + 86400_000).toISOString(),
			email_mismatch: false
		});
		acceptMock.mockResolvedValue({
			workspace_id: 'ws-household',
			workspace_name: 'Kingdon Household',
			role: 'member',
			is_new_user: false,
			redirect_url: 'http://localhost:5173/budget'
		});

		const { getByTestId, getByText } = render(InvitePage);
		await waitFor(() => {
			expect(getByText('Kingdon Household')).toBeTruthy();
		});

		await fireEvent.click(getByTestId('accept-invite-btn'));
		await waitFor(() => {
			expect(acceptMock).toHaveBeenCalledWith('raw-tok-123', '');
			expect(setPendingMock).toHaveBeenCalledWith('ws-household');
			expect(gotoMock).toHaveBeenCalledWith('/budget');
		});
	});

	it('displays expired and email mismatch error states clearly', async () => {
		previewMock.mockResolvedValueOnce({
			workspace_name: 'Kingdon Household',
			email: 'jane@example.com',
			role: 'member',
			status: 'EXPIRED',
			expires_at: '2026-01-01T00:00:00Z',
			email_mismatch: false
		});

		const { getByTestId } = render(InvitePage);
		await waitFor(() => {
			expect(getByTestId('invite-error').textContent).toContain('expired');
		});

		previewMock.mockRejectedValueOnce(new ApiError(403, 'email_mismatch', 'email_mismatch'));
		const second = render(InvitePage);
		await waitFor(() => {
			expect(second.getByTestId('switch-account-btn')).toBeTruthy();
		});
	});

	it('maps new 409 conflict codes to specific guidance instead of revoked', async () => {
		const cases = [
			{ code: 'email_already_registered', expected: 'already exists' },
			{ code: 'invitation_already_claimed', expected: 'different email address' },
			{ code: 'invitation_state_changed', expected: 'reload the page and try again' },
			{ code: 'invitation_already_revoked', expected: 'revoked by the workspace owner' },
			{ code: 'invitation_already_accepted', expected: 'already been accepted' },
			{ code: 'unexpected_conflict', expected: 'no longer available' }
		];

		for (const tc of cases) {
			previewMock.mockResolvedValueOnce({
				workspace_name: 'Kingdon Household',
				email: 'jane@example.com',
				role: 'member',
				status: 'PENDING',
				expires_at: new Date(Date.now() + 86400_000).toISOString(),
				email_mismatch: false
			});
			acceptMock.mockRejectedValueOnce(new ApiError(409, tc.code, tc.code));

			const view = render(InvitePage);
			await waitFor(() => {
				expect(view.getByTestId('accept-invite-btn')).toBeTruthy();
			});
			await fireEvent.click(view.getByTestId('accept-invite-btn'));
			await waitFor(() => {
				expect(view.getByTestId('invite-error').textContent).toContain(tc.expected);
			});
			view.unmount();
		}
	});
});

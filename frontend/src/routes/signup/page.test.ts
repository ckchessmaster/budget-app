import { fireEvent, render, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const { validateMock, redeemMock, pageState } = vi.hoisted(() => ({
	validateMock: vi.fn(),
	redeemMock: vi.fn(),
	pageState: {
		url: new URL('http://localhost:5173/signup?invite=raw-invite-tok')
	}
}));

vi.mock('$app/state', () => ({ page: pageState }));
vi.mock('$lib/api/admin', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/admin')>('$lib/api/admin');
	return {
		...actual,
		validatePlatformInvite: (...args: unknown[]) => validateMock(...args),
		redeemPlatformInvite: (...args: unknown[]) => redeemMock(...args)
	};
});

import { ApiError } from '$lib/api/workspaces';
import SignupPage from './+page.svelte';

describe('/signup page', () => {
	beforeEach(() => {
		vi.clearAllMocks();
		pageState.url = new URL('http://localhost:5173/signup?invite=raw-invite-tok');
	});

	it('validates invite token, locks pre-filled email, omits name/username, and redirects to enrollment URL', async () => {
		validateMock.mockResolvedValue({
			valid: true,
			expires_at: new Date(Date.now() + 86400_000).toISOString(),
			email: 'mike@example.com'
		});
		redeemMock.mockResolvedValue({
			setup_url: 'https://auth.example.com/if/flow/budget-enrollment/?itoken=inv-123&next=%2Flogin'
		});

		const assignSpy = vi.fn();
		Object.defineProperty(window, 'location', {
			value: { ...window.location, assign: assignSpy },
			writable: true
		});

		const { getByLabelText, getByTestId, queryByLabelText } = render(SignupPage);
		await waitFor(() => {
			expect(getByTestId('signup-submit-btn')).toBeTruthy();
		});

		expect(queryByLabelText('Full Name')).toBeNull();
		expect(queryByLabelText('Username')).toBeNull();

		const emailInput = getByLabelText('Email Address') as HTMLInputElement;
		expect(emailInput.value).toBe('mike@example.com');
		expect(emailInput.readOnly).toBe(true);

		await fireEvent.submit(getByTestId('signup-submit-btn').closest('form')!);

		await waitFor(() => {
			expect(redeemMock).toHaveBeenCalledWith({
				token: 'raw-invite-tok',
				email: 'mike@example.com'
			});
			expect(assignSpy).toHaveBeenCalledWith(
				'https://auth.example.com/if/flow/budget-enrollment/?itoken=inv-123&next=%2Flogin'
			);
		});
	});

	it('allows entering email for open invites and shows sign-in link on existing email conflict', async () => {
		validateMock.mockResolvedValue({
			valid: true,
			expires_at: new Date(Date.now() + 86400_000).toISOString()
		});
		redeemMock.mockRejectedValue(
			new ApiError(409, 'email_already_registered', 'email_already_registered')
		);

		const { getByLabelText, getByTestId } = render(SignupPage);
		await waitFor(() => {
			expect(getByTestId('signup-submit-btn')).toBeTruthy();
		});

		const emailInput = getByLabelText('Email Address') as HTMLInputElement;
		expect(emailInput.readOnly).toBe(false);
		await fireEvent.input(emailInput, { target: { value: 'existing@example.com' } });
		await fireEvent.submit(getByTestId('signup-submit-btn').closest('form')!);

		await waitFor(() => {
			const alert = getByTestId('signup-submit-error');
			expect(alert.textContent).toContain('already exists');
			expect(alert.querySelector('a[href="/login"]')).toBeTruthy();
		});
	});

	it('shows error state when invite token is expired or already redeemed', async () => {
		validateMock.mockRejectedValue(
			new ApiError(409, 'invitation_already_redeemed', 'invitation_already_redeemed')
		);

		const { getByTestId } = render(SignupPage);
		await waitFor(() => {
			expect(getByTestId('signup-invite-error').textContent).toContain('already been redeemed');
		});
	});

	it('shows claimed error with sign-in link when an open invite was already claimed by another email', async () => {
		validateMock.mockResolvedValue({
			valid: true,
			expires_at: new Date(Date.now() + 86400_000).toISOString()
		});
		redeemMock.mockRejectedValue(
			new ApiError(409, 'invitation_already_claimed', 'invitation_already_claimed')
		);

		const { getByLabelText, getByTestId } = render(SignupPage);
		await waitFor(() => {
			expect(getByTestId('signup-submit-btn')).toBeTruthy();
		});
		await fireEvent.input(getByLabelText('Email Address'), {
			target: { value: 'other@example.com' }
		});
		await fireEvent.submit(getByTestId('signup-submit-btn').closest('form')!);

		await waitFor(() => {
			const alert = getByTestId('signup-submit-error');
			expect(alert.textContent).toContain('already been claimed');
			expect(alert.querySelector('a[href="/login"]')).toBeTruthy();
		});
	});
});

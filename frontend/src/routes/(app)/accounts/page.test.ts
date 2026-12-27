import { fireEvent, render, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const {
	gotoMock,
	fetchAccountsMock,
	fetchSolvencyReportMock,
	fetchCategoriesMock,
	fetchMonthBudgetMock,
	fetchPlaidStatusMock,
	fetchStripeStatusMock,
	fetchPrivacyStatusMock,
	connectPrivacyMock,
	fetchPrivacyCardsMock,
	triggerPrivacySyncMock,
	updatePrivacyCardMock,
	updatePrivacySettingsMock,
	disconnectPrivacyMock,
	createPrivacyCardMock,
	fetchWorkflowStatusMock
} = vi.hoisted(() => ({
	gotoMock: vi.fn(),
	fetchAccountsMock: vi.fn(),
	fetchSolvencyReportMock: vi.fn(),
	fetchCategoriesMock: vi.fn(),
	fetchMonthBudgetMock: vi.fn(),
	fetchPlaidStatusMock: vi.fn(),
	fetchStripeStatusMock: vi.fn(),
	fetchPrivacyStatusMock: vi.fn(),
	connectPrivacyMock: vi.fn(),
	fetchPrivacyCardsMock: vi.fn(),
	triggerPrivacySyncMock: vi.fn(),
	updatePrivacyCardMock: vi.fn(),
	updatePrivacySettingsMock: vi.fn(),
	disconnectPrivacyMock: vi.fn(),
	createPrivacyCardMock: vi.fn(),
	fetchWorkflowStatusMock: vi.fn()
}));

vi.mock('$app/navigation', () => ({ goto: gotoMock }));

// Backed by Svelte's `state` so workspace/demo mutations after render re-run the
// page's $effect, like the real rune stores do.
vi.mock('$lib/stores/auth.svelte', () => ({
	auth: {
		isAuthenticated: true,
		canAccessOffline: false,
		isPlatformAdmin: false,
		ready: vi.fn().mockResolvedValue(undefined)
	}
}));
vi.mock('$lib/stores/workspace.svelte', async () => {
	const { createReactiveWorkspaceMock } = await import('../../../test-utils/reactiveStores.svelte');
	return { workspace: createReactiveWorkspaceMock() };
});
vi.mock('$lib/stores/demo.svelte', async () => {
	const { createReactiveDemoMock } = await import('../../../test-utils/reactiveStores.svelte');
	return { demo: createReactiveDemoMock() };
});

vi.mock('$lib/api/transactions', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/transactions')>(
		'$lib/api/transactions'
	);
	return {
		...actual,
		fetchAccounts: (...args: unknown[]) => fetchAccountsMock(...args),
		fetchSolvencyReport: (...args: unknown[]) => fetchSolvencyReportMock(...args)
	};
});
vi.mock('$lib/api/budget', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/budget')>('$lib/api/budget');
	return {
		...actual,
		fetchCategories: (...args: unknown[]) => fetchCategoriesMock(...args),
		fetchMonthBudget: (...args: unknown[]) => fetchMonthBudgetMock(...args)
	};
});
vi.mock('$lib/api/plaid', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/plaid')>('$lib/api/plaid');
	return {
		...actual,
		fetchPlaidStatus: (...args: unknown[]) => fetchPlaidStatusMock(...args)
	};
});
vi.mock('$lib/api/stripe', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/stripe')>('$lib/api/stripe');
	return {
		...actual,
		fetchStripeStatus: (...args: unknown[]) => fetchStripeStatusMock(...args)
	};
});
// pollPrivacyWorkflow is deliberately NOT overridden: the page and PrivacySection
// share the real helper, which polls through the mocked fetchWorkflowStatus below.
vi.mock('$lib/api/privacy', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/privacy')>('$lib/api/privacy');
	return {
		...actual,
		fetchPrivacyStatus: (...args: unknown[]) => fetchPrivacyStatusMock(...args),
		connectPrivacy: (...args: unknown[]) => connectPrivacyMock(...args),
		fetchPrivacyCards: (...args: unknown[]) => fetchPrivacyCardsMock(...args),
		triggerPrivacySync: (...args: unknown[]) => triggerPrivacySyncMock(...args),
		updatePrivacyCard: (...args: unknown[]) => updatePrivacyCardMock(...args),
		updatePrivacySettings: (...args: unknown[]) => updatePrivacySettingsMock(...args),
		disconnectPrivacy: (...args: unknown[]) => disconnectPrivacyMock(...args),
		createPrivacyCard: (...args: unknown[]) => createPrivacyCardMock(...args)
	};
});
vi.mock('$lib/api/simplefin', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/simplefin')>('$lib/api/simplefin');
	return {
		...actual,
		fetchWorkflowStatus: (...args: unknown[]) => fetchWorkflowStatusMock(...args)
	};
});

// Modals not under test: stub them so the page test does not pull in Plaid Link,
// Stripe.js, or the migration preview machinery.
vi.mock('$lib/components/accounts/AccountModal.svelte', () => ({ default: () => null }));
vi.mock('$lib/components/accounts/PlaidSetupModal.svelte', () => ({ default: () => null }));
vi.mock('$lib/components/accounts/StripeSetupModal.svelte', () => ({ default: () => null }));
vi.mock('$lib/components/accounts/SimpleFINSetupModal.svelte', () => ({ default: () => null }));

import AccountsPage from './+page.svelte';
import { workspace as workspaceStore } from '$lib/stores/workspace.svelte';
import type { PrivacyCard, PrivacyStatusResponse } from '$lib/types/privacy';

// The mock exposes a settable currentRole; the real store's is a read-only getter.
const workspace = workspaceStore as unknown as {
	activeWorkspaceId: string;
	currentRole: string;
};

function notConnectedStatus(): PrivacyStatusResponse {
	return {
		connected: false,
		is_enabled: false,
		show_declined_in_catchup: false,
		has_webhook_secret: false,
		webhook_url: '',
		last_synced_at: null,
		last_sync_error: null
	};
}

function connectedStatus(overrides: Partial<PrivacyStatusResponse> = {}): PrivacyStatusResponse {
	return {
		connected: true,
		is_enabled: true,
		show_declined_in_catchup: false,
		has_webhook_secret: false,
		webhook_url: 'https://example.test/api/v1/privacy/webhook',
		last_synced_at: '2026-12-01T12:00:00.000Z',
		last_sync_error: null,
		...overrides
	};
}

function card(overrides: Partial<PrivacyCard> = {}): PrivacyCard {
	return {
		id: 'card-1',
		workspace_id: 'ws-1',
		card_token: 'tok-1',
		last_four: '1234',
		memo: 'Groceries',
		hostname: '',
		card_type: 'MERCHANT_LOCKED',
		state: 'OPEN',
		spend_limit_cents: 50000,
		spend_limit_duration: 'MONTHLY',
		category_id: null,
		sync_envelope_limit: false,
		auto_pause_when_depleted: false,
		paused_by_app: false,
		created_at: '2026-12-01T00:00:00.000Z',
		updated_at: '2026-12-01T00:00:00.000Z',
		...overrides
	};
}

async function startConnectFlow(apiKey = 'pk_live_abc') {
	const { getByTestId } = render(AccountsPage);
	await waitFor(() => expect(getByTestId('connect-privacy-btn')).toBeTruthy());
	await fireEvent.click(getByTestId('connect-privacy-btn'));
	await fireEvent.input(getByTestId('privacy-api-key-input'), { target: { value: apiKey } });
	await fireEvent.click(getByTestId('privacy-connect-submit-btn'));
}

describe('accounts page — Privacy.com connect flow', () => {
	beforeEach(() => {
		vi.clearAllMocks();
		HTMLDialogElement.prototype.showModal = vi.fn(function (this: HTMLDialogElement) {
			this.setAttribute('open', '');
		});
		HTMLDialogElement.prototype.close = vi.fn(function (this: HTMLDialogElement) {
			this.removeAttribute('open');
			this.dispatchEvent(new Event('close'));
		});
		workspace.currentRole = 'owner';
		workspace.activeWorkspaceId = 'ws-1';
		fetchAccountsMock.mockResolvedValue([]);
		fetchSolvencyReportMock.mockResolvedValue(null);
		fetchCategoriesMock.mockResolvedValue([]);
		fetchMonthBudgetMock.mockResolvedValue({ categories: [] });
		fetchPlaidStatusMock.mockResolvedValue(null);
		fetchStripeStatusMock.mockResolvedValue(null);
		fetchPrivacyStatusMock.mockResolvedValue(notConnectedStatus());
		fetchPrivacyCardsMock.mockResolvedValue([]);
		fetchWorkflowStatusMock.mockResolvedValue({ status: 'COMPLETED' });
	});

	it('refetches cards and completes the banner once the initial sync finishes', async () => {
		let resolvePoll!: (value: { status: string }) => void;
		fetchWorkflowStatusMock.mockImplementation(
			() =>
				new Promise((resolve) => {
					resolvePoll = resolve;
				})
		);
		connectPrivacyMock.mockResolvedValue({
			...connectedStatus(),
			workflow_id: 'privacy-wf-1'
		});
		// First card fetch (before the sync finishes) is empty; the refetch after
		// the sync completes returns the card the sync produced.
		fetchPrivacyCardsMock.mockResolvedValueOnce([]).mockResolvedValueOnce([card()]);
		fetchPrivacyStatusMock
			.mockResolvedValueOnce(notConnectedStatus())
			.mockResolvedValue(connectedStatus());

		await startConnectFlow();

		await waitFor(() =>
			expect(document.body.textContent).toContain(
				'Connected to Privacy.com. Initial sync started.'
			)
		);
		await waitFor(() => expect(document.body.textContent).toContain('Virtual Cards (0)'));
		expect(fetchWorkflowStatusMock).toHaveBeenCalledWith('privacy-wf-1');

		resolvePoll({ status: 'COMPLETED' });

		await waitFor(() =>
			expect(document.body.textContent).toContain(
				'Connected to Privacy.com. Initial sync completed.'
			)
		);
		await waitFor(() => expect(document.body.textContent).toContain('•••• 1234'));
		expect(fetchPrivacyCardsMock).toHaveBeenCalledTimes(2);
		expect(fetchAccountsMock).toHaveBeenCalledTimes(2);
		expect(document.body.textContent).not.toContain('Initial sync started.');
	});

	it('reports a failed initial sync in the banner instead of leaving it stuck', async () => {
		connectPrivacyMock.mockResolvedValue({
			...connectedStatus(),
			workflow_id: 'privacy-wf-2'
		});
		fetchWorkflowStatusMock.mockResolvedValue({
			status: 'FAILED',
			last_error: 'Privacy.com rejected the API key'
		});
		fetchPrivacyStatusMock
			.mockResolvedValueOnce(notConnectedStatus())
			.mockResolvedValue(connectedStatus());

		await startConnectFlow();

		await waitFor(() =>
			expect(document.body.textContent).toContain(
				'Connected to Privacy.com, but the initial sync failed: Privacy.com rejected the API key'
			)
		);
		expect(document.body.textContent).not.toContain('Initial sync started.');
		// The cards section still mounts and refetches even after a failed sync.
		await waitFor(() => expect(fetchPrivacyCardsMock).toHaveBeenCalledTimes(2));
	});

	it('drops the connect feedback when the workspace switches during the sync poll', async () => {
		let resolvePoll!: (value: { status: string }) => void;
		fetchWorkflowStatusMock.mockImplementation(
			() =>
				new Promise((resolve) => {
					resolvePoll = resolve;
				})
		);
		connectPrivacyMock.mockResolvedValue({
			...connectedStatus(),
			workflow_id: 'privacy-wf-3'
		});

		const { getByTestId, queryByTestId } = render(AccountsPage);
		await waitFor(() => expect(getByTestId('connect-privacy-btn')).toBeTruthy());
		await fireEvent.click(getByTestId('connect-privacy-btn'));
		await fireEvent.input(getByTestId('privacy-api-key-input'), { target: { value: 'pk_live_abc' } });
		await fireEvent.click(getByTestId('privacy-connect-submit-btn'));

		await waitFor(() =>
			expect(document.body.textContent).toContain(
				'Connected to Privacy.com. Initial sync started.'
			)
		);

		// Switch workspace while the poll is still in flight; ws-2 has no Privacy connection.
		workspace.activeWorkspaceId = 'ws-2';
		await waitFor(() => expect(fetchAccountsMock).toHaveBeenCalledTimes(2));

		resolvePoll({ status: 'COMPLETED' });

		// The late completion must not resurrect the old workspace's banner or section.
		await waitFor(() =>
			expect(document.body.textContent).not.toContain('Initial sync completed.')
		);
		expect(queryByTestId('privacy-connections-section')).toBeNull();
		expect(document.body.textContent).not.toContain('Initial sync started.');
		// The guarded flow must not trigger a third account load for the new workspace.
		expect(fetchAccountsMock).toHaveBeenCalledTimes(2);
		expect(getByTestId('connect-privacy-btn')).toBeTruthy();
	});
});
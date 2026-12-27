import { fireEvent, render, waitFor, within } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const {
	fetchMonthBudgetMock,
	fetchPrivacyCardsMock,
	fetchPrivacyStatusMock,
	triggerPrivacySyncMock,
	updatePrivacyCardMock,
	updatePrivacySettingsMock,
	disconnectPrivacyMock,
	createPrivacyCardMock,
	fetchWorkflowStatusMock
} = vi.hoisted(() => ({
	fetchMonthBudgetMock: vi.fn(),
	fetchPrivacyCardsMock: vi.fn(),
	fetchPrivacyStatusMock: vi.fn(),
	triggerPrivacySyncMock: vi.fn(),
	updatePrivacyCardMock: vi.fn(),
	updatePrivacySettingsMock: vi.fn(),
	disconnectPrivacyMock: vi.fn(),
	createPrivacyCardMock: vi.fn(),
	fetchWorkflowStatusMock: vi.fn()
}));

vi.mock('$lib/api/budget', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/budget')>('$lib/api/budget');
	return {
		...actual,
		fetchMonthBudget: (...args: unknown[]) => fetchMonthBudgetMock(...args)
	};
});

vi.mock('$lib/api/privacy', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/privacy')>('$lib/api/privacy');
	return {
		...actual,
		fetchPrivacyCards: (...args: unknown[]) => fetchPrivacyCardsMock(...args),
		fetchPrivacyStatus: (...args: unknown[]) => fetchPrivacyStatusMock(...args),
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

// Reactive store mocks so mutations after render (workspace switch, demo reset)
// actually re-run the component's $effect, like the real rune stores do.
vi.mock('$lib/stores/workspace.svelte', async () => {
	const { createReactiveWorkspaceMock } = await import('../../../test-utils/reactiveStores.svelte');
	return { workspace: createReactiveWorkspaceMock() };
});
vi.mock('$lib/stores/demo.svelte', async () => {
	const { createReactiveDemoMock } = await import('../../../test-utils/reactiveStores.svelte');
	return { demo: createReactiveDemoMock() };
});

import PrivacySection from './PrivacySection.svelte';
import { workspace as workspaceStore } from '$lib/stores/workspace.svelte';
import { demo } from '$lib/stores/demo.svelte';
import type { PrivacyCard, PrivacyStatusResponse } from '$lib/types/privacy';

// The mock exposes a settable currentRole; the real store's is a read-only getter.
const workspace = workspaceStore as unknown as {
	activeWorkspaceId: string;
	currentRole: string;
	isOwner: boolean;
	canEdit: boolean;
};

const CATEGORIES = [{ id: 'cat-1', name: 'Groceries', groupName: 'Monthly' }];

function connectedStatus(
	overrides: Partial<PrivacyStatusResponse> = {}
): PrivacyStatusResponse {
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

function renderSection(
	status: PrivacyStatusResponse = connectedStatus(),
	props: Record<string, unknown> = {}
) {
	return render(PrivacySection, {
		props: {
			status,
			onStatusChange: vi.fn(),
			onDisconnected: vi.fn(),
			...props
		}
	});
}

describe('PrivacySection', () => {
	beforeEach(() => {
		vi.clearAllMocks();
		workspace.currentRole = 'owner';
		workspace.activeWorkspaceId = 'ws-1';
		demo.dataVersion = 0;
		fetchMonthBudgetMock.mockResolvedValue({ categories: CATEGORIES });
		fetchPrivacyCardsMock.mockResolvedValue([]);
		fetchWorkflowStatusMock.mockResolvedValue({ status: 'COMPLETED' });
		fetchPrivacyStatusMock.mockResolvedValue(connectedStatus());
	});

	it('renders connection metadata and the virtual cards table', async () => {
		fetchPrivacyCardsMock.mockResolvedValue([card()]);
		const { getByTestId, getByText } = renderSection();

		await waitFor(() => expect(getByText('•••• 1234')).toBeTruthy());
		expect(getByText(/api\/v1\/privacy\/webhook/)).toBeTruthy();
		expect(getByText('Groceries')).toBeTruthy();
		expect(getByText('•••• 1234')).toBeTruthy();
		expect(getByText('OPEN')).toBeTruthy();
		expect(fetchPrivacyCardsMock).toHaveBeenCalledWith(false);
	});

	it('copies the webhook URL to the clipboard', async () => {
		const writeText = vi.fn().mockResolvedValue(undefined);
		Object.defineProperty(navigator, 'clipboard', {
			configurable: true,
			value: { writeText }
		});
		const { getByTestId, getByText } = renderSection();

		await waitFor(() => expect(getByTestId('privacy-copy-webhook-btn')).toBeTruthy());
		await fireEvent.click(getByTestId('privacy-copy-webhook-btn'));

		await waitFor(() => expect(writeText).toHaveBeenCalled());
		expect(getByText('Copied')).toBeTruthy();
	});

	it('shows the last sync error when present', async () => {
		const { getByText } = renderSection(
			connectedStatus({ last_sync_error: 'Privacy.com rate limited' })
		);
		await waitFor(() => expect(getByText('Privacy.com rate limited')).toBeTruthy());
	});

	it('runs Sync Now, polls the workflow, and refreshes status and cards', async () => {
		const onStatusChange = vi.fn();
		const refreshed = connectedStatus({ last_synced_at: '2026-12-27T09:00:00.000Z' });
		fetchPrivacyStatusMock.mockResolvedValue(refreshed);
		triggerPrivacySyncMock.mockResolvedValue({ workflow_id: 'privacy-wf-1' });

		const { getByTestId, getByText } = renderSection(connectedStatus(), { onStatusChange });
		await waitFor(() => expect(getByTestId('privacy-sync-btn')).toBeTruthy());

		await fireEvent.click(getByTestId('privacy-sync-btn'));

		await waitFor(() => {
			expect(triggerPrivacySyncMock).toHaveBeenCalled();
			expect(fetchWorkflowStatusMock).toHaveBeenCalledWith('privacy-wf-1');
			expect(onStatusChange).toHaveBeenCalledWith(refreshed);
			expect(getByText('Privacy.com sync completed.')).toBeTruthy();
		});
		expect(fetchPrivacyCardsMock).toHaveBeenCalledTimes(2);
	});

	it('surfaces a failed sync workflow as an error', async () => {
		fetchWorkflowStatusMock.mockResolvedValue({
			status: 'FAILED',
			last_error: 'Privacy.com sync workflow failed'
		});
		const { getByTestId, getByText } = renderSection();
		await waitFor(() => expect(getByTestId('privacy-sync-btn')).toBeTruthy());

		triggerPrivacySyncMock.mockResolvedValue({ workflow_id: 'privacy-wf-2' });
		await fireEvent.click(getByTestId('privacy-sync-btn'));

		await waitFor(() => expect(getByText('Privacy.com sync workflow failed')).toBeTruthy());
	});

	it('toggles Show declined in Catch Up and reports the new status', async () => {
		const onStatusChange = vi.fn();
		const updated = connectedStatus({ show_declined_in_catchup: true });
		updatePrivacySettingsMock.mockResolvedValue(updated);

		const { getByTestId } = renderSection(connectedStatus(), { onStatusChange });
		await waitFor(() => expect(getByTestId('privacy-show-declined-checkbox')).toBeTruthy());

		const checkbox = getByTestId('privacy-show-declined-checkbox') as HTMLInputElement;
		await fireEvent.click(checkbox);

		await waitFor(() => {
			expect(updatePrivacySettingsMock).toHaveBeenCalledWith({
				show_declined_in_catchup: true
			});
			expect(onStatusChange).toHaveBeenCalledWith(updated);
		});
	});

	it('refetches cards when Show closed / single-use is enabled', async () => {
		fetchPrivacyCardsMock.mockResolvedValue([]);
		const { getByTestId } = renderSection();
		await waitFor(() => expect(getByTestId('privacy-show-closed-checkbox')).toBeTruthy());

		const checkbox = getByTestId('privacy-show-closed-checkbox') as HTMLInputElement;
		await fireEvent.click(checkbox);

		await waitFor(() => expect(fetchPrivacyCardsMock).toHaveBeenCalledWith(true));
	});

	it('patches a card category', async () => {
		fetchPrivacyCardsMock.mockResolvedValue([card()]);
		updatePrivacyCardMock.mockResolvedValue(card({ category_id: 'cat-1' }));

		const { getByTestId } = renderSection();
		await waitFor(() => expect(getByTestId('privacy-card-0-cat-trigger')).toBeTruthy());

		await fireEvent.click(getByTestId('privacy-card-0-cat-trigger'));
		await fireEvent.click(getByTestId('privacy-card-0-cat-option'));

		await waitFor(() => {
			expect(updatePrivacyCardMock).toHaveBeenCalledWith('tok-1', { category_id: 'cat-1' });
		});
	});

	it('clears a card category through the empty option', async () => {
		fetchPrivacyCardsMock.mockResolvedValue([card({ category_id: 'cat-1' })]);
		updatePrivacyCardMock.mockResolvedValue(card({ category_id: null }));

		const { getByTestId } = renderSection();
		await waitFor(() => expect(getByTestId('privacy-card-0-cat-trigger')).toBeTruthy());

		await fireEvent.click(getByTestId('privacy-card-0-cat-trigger'));
		await fireEvent.click(getByTestId('privacy-card-0-cat-empty'));

		await waitFor(() => {
			expect(updatePrivacyCardMock).toHaveBeenCalledWith('tok-1', { clear_category: true });
		});
	});

	it('patches Sync Limit and Auto-Pause guardrails', async () => {
		fetchPrivacyCardsMock.mockResolvedValue([card({ category_id: 'cat-1' })]);
		updatePrivacyCardMock.mockImplementation(
			async (_token: string, patch: Record<string, boolean>) =>
				card({ category_id: 'cat-1', ...patch }) as PrivacyCard
		);

		const { getByTestId } = renderSection();
		await waitFor(() => expect(getByTestId('privacy-card-0-sync-limit')).toBeTruthy());

		await fireEvent.click(getByTestId('privacy-card-0-sync-limit'));
		await waitFor(() => {
			expect(updatePrivacyCardMock).toHaveBeenCalledWith('tok-1', {
				sync_envelope_limit: true
			});
		});

		await fireEvent.click(getByTestId('privacy-card-0-auto-pause'));
		await waitFor(() => {
			expect(updatePrivacyCardMock).toHaveBeenCalledWith('tok-1', {
				auto_pause_when_depleted: true
			});
		});
	});

	it('opens the card drawer and refreshes after creating a card', async () => {
		fetchPrivacyCardsMock.mockResolvedValue([]);
		createPrivacyCardMock.mockResolvedValue(card());

		const { container, getByTestId, getByText } = renderSection();
		await waitFor(() => expect(getByTestId('privacy-new-card-btn')).toBeTruthy());

		await fireEvent.click(getByTestId('privacy-new-card-btn'));
		const memoInput = container.querySelector('input[placeholder="e.g. Groceries"]') as
			| HTMLInputElement
			| null;
		expect(memoInput).toBeTruthy();
		await fireEvent.input(memoInput as HTMLInputElement, { target: { value: 'New Card' } });

		const createBtn = Array.from(container.querySelectorAll('button')).find((b) =>
			b.textContent?.includes('Create Card')
		) as HTMLButtonElement;
		await fireEvent.click(createBtn);

		await waitFor(() => {
			expect(createPrivacyCardMock).toHaveBeenCalledWith(
				expect.objectContaining({ memo: 'New Card', type: 'MERCHANT_LOCKED' })
			);
			expect(getByText('Privacy.com virtual card created.')).toBeTruthy();
		});
		expect(fetchPrivacyCardsMock).toHaveBeenCalledTimes(2);
	});

	it('confirms before disconnecting and reports the disconnect', async () => {
		const onDisconnected = vi.fn();
		const { getByTestId, queryByTestId } = renderSection(connectedStatus(), { onDisconnected });
		await waitFor(() => expect(getByTestId('privacy-disconnect-btn')).toBeTruthy());

		await fireEvent.click(getByTestId('privacy-disconnect-btn'));
		expect(queryByTestId('privacy-disconnect-confirm-btn')).toBeTruthy();

		await fireEvent.click(getByTestId('privacy-disconnect-cancel-btn'));
		expect(disconnectPrivacyMock).not.toHaveBeenCalled();
		expect(queryByTestId('privacy-disconnect-confirm-btn')).toBeNull();

		await fireEvent.click(getByTestId('privacy-disconnect-btn'));
		await fireEvent.click(getByTestId('privacy-disconnect-confirm-btn'));

		await waitFor(() => {
			expect(disconnectPrivacyMock).toHaveBeenCalled();
			expect(onDisconnected).toHaveBeenCalled();
		});
	});

	it('hides owner-only controls from members', async () => {
		workspace.currentRole = 'member';
		const { getByTestId, queryByTestId } = renderSection();

		await waitFor(() => expect(getByTestId('privacy-sync-btn')).toBeTruthy());
		expect(queryByTestId('privacy-new-card-btn')).toBeNull();
		expect(queryByTestId('privacy-show-declined-checkbox')).toBeNull();
		expect(queryByTestId('privacy-disconnect-btn')).toBeNull();
	});

	it('hides mutating controls from read-only members', async () => {
		workspace.currentRole = 'read_only';
		fetchPrivacyCardsMock.mockResolvedValue([card({ category_id: 'cat-1' })]);
		const { getByTestId, queryByTestId } = renderSection();

		await waitFor(() => expect(getByTestId('privacy-card-0-cat-trigger')).toBeTruthy());
		expect(queryByTestId('privacy-sync-btn')).toBeNull();
		expect(queryByTestId('privacy-new-card-btn')).toBeNull();
		expect(getByTestId('privacy-card-0-cat-trigger').hasAttribute('disabled')).toBe(true);
	});

	it('surfaces an external feedback banner after connecting', async () => {
		const { getByText } = renderSection(connectedStatus(), {
			externalFeedback: 'Connected to Privacy.com. Initial sync started.'
		});
		await waitFor(() =>
			expect(getByText('Connected to Privacy.com. Initial sync started.')).toBeTruthy()
		);
	});

	it('keeps a loading placeholder out of the way once cards resolve', async () => {
		const { getByTestId, queryByText } = renderSection();
		await waitFor(() => expect(getByTestId('privacy-connections-section')).toBeTruthy());
		await waitFor(() =>
			expect(queryByText('Loading Privacy.com cards...')).toBeNull()
		);
		// Guardrail checkboxes stay visible in the table header context.
		expect(within(getByTestId('privacy-connections-section')).getByText('Virtual Cards (0)')).toBeTruthy();
	});

	it('refetches cards when the parent bumps refreshToken', async () => {
		fetchPrivacyCardsMock.mockResolvedValueOnce([]).mockResolvedValueOnce([card()]);
		const baseProps = {
			status: connectedStatus(),
			onStatusChange: vi.fn(),
			onDisconnected: vi.fn()
		};
		const view = render(PrivacySection, { props: baseProps });

		await waitFor(() => expect(view.getByText('Virtual Cards (0)')).toBeTruthy());
		expect(fetchPrivacyCardsMock).toHaveBeenCalledTimes(1);

		view.rerender({ ...baseProps, refreshToken: 1 });

		await waitFor(() => expect(view.getByText('•••• 1234')).toBeTruthy());
		expect(fetchPrivacyCardsMock).toHaveBeenCalledTimes(2);
	});

	it('clears previous cards and transient state on a workspace switch', async () => {
		fetchPrivacyCardsMock.mockResolvedValueOnce([card()]);
		const { getByTestId, getByText, queryByTestId, queryByText } = renderSection();
		await waitFor(() => expect(getByText('•••• 1234')).toBeTruthy());

		// Transient state that belongs to ws-1 only.
		await fireEvent.click(getByTestId('privacy-disconnect-btn'));
		expect(queryByTestId('privacy-disconnect-confirm-btn')).toBeTruthy();
		await fireEvent.click(getByTestId('privacy-show-closed-checkbox'));
		await waitFor(() => expect(fetchPrivacyCardsMock).toHaveBeenCalledWith(true));

		workspace.activeWorkspaceId = 'ws-2';

		// Previous workspace's rows are gone and the fresh load used the reset state.
		await waitFor(() => expect(queryByText('•••• 1234')).toBeNull());
		await waitFor(() => expect(getByText('Virtual Cards (0)')).toBeTruthy());
		expect(queryByTestId('privacy-disconnect-confirm-btn')).toBeNull();
		expect(fetchPrivacyCardsMock).toHaveBeenLastCalledWith(false);
	});

	it('clears previous cards on a demo reset (dataVersion bump)', async () => {
		fetchPrivacyCardsMock.mockResolvedValueOnce([card()]);
		const { getByText, queryByText } = renderSection();
		await waitFor(() => expect(getByText('•••• 1234')).toBeTruthy());

		demo.dataVersion = 1;

		await waitFor(() => expect(queryByText('•••• 1234')).toBeNull());
		expect(fetchPrivacyCardsMock).toHaveBeenCalledTimes(2);
	});

	it('ignores an out-of-order card response from a stale workspace', async () => {
		function deferred<T = PrivacyCard[]>() {
			let resolve!: (value: T) => void;
			const promise = new Promise<T>((res) => {
				resolve = res;
			});
			return { promise, resolve };
		}
		const stale = deferred();
		const fresh = deferred();
		fetchPrivacyCardsMock
			.mockImplementationOnce(() => stale.promise)
			.mockImplementationOnce(() => fresh.promise);

		const { getByTestId, queryByText } = renderSection();
		await waitFor(() => expect(fetchPrivacyCardsMock).toHaveBeenCalledTimes(1));

		workspace.activeWorkspaceId = 'ws-2';
		await waitFor(() => expect(fetchPrivacyCardsMock).toHaveBeenCalledTimes(2));

		// The newer response lands first, then the stale one arrives late.
		fresh.resolve([card({ card_token: 'tok-new', memo: 'Fresh card' })]);
		await waitFor(() => expect(queryByText('Fresh card')).toBeTruthy());
		stale.resolve([card({ card_token: 'tok-old', memo: 'Stale card' })]);

		await waitFor(() => expect(fetchPrivacyCardsMock).toHaveBeenCalledTimes(2));
		expect(queryByText('Stale card')).toBeNull();
		expect(queryByText('Fresh card')).toBeTruthy();
		expect(getByTestId('privacy-connections-section')).toBeTruthy();
	});
});
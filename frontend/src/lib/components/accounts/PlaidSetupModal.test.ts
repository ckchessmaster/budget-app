import { fireEvent, render, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { setPlaidFactoryForTests } from '$lib/plaid/link';

const {
	createLinkTokenMock,
	exchangeMock,
	linkAccountsMock,
	logLinkEventMock,
	markReconnectedMock,
	runPreviewMock
} = vi.hoisted(() => ({
	createLinkTokenMock: vi.fn(),
	exchangeMock: vi.fn(),
	linkAccountsMock: vi.fn(),
	logLinkEventMock: vi.fn().mockResolvedValue(undefined),
	markReconnectedMock: vi.fn(),
	runPreviewMock: vi.fn()
}));

vi.mock('$lib/api/plaid', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/plaid')>('$lib/api/plaid');
	return {
		...actual,
		createPlaidLinkToken: (...args: unknown[]) => createLinkTokenMock(...args),
		exchangePlaidPublicToken: (...args: unknown[]) => exchangeMock(...args),
		linkPlaidAccounts: (...args: unknown[]) => linkAccountsMock(...args),
		logPlaidLinkEvent: (...args: unknown[]) => logLinkEventMock(...args),
		markPlaidItemReconnected: (...args: unknown[]) => markReconnectedMock(...args)
	};
});

vi.mock('$lib/api/migration', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/migration')>('$lib/api/migration');
	return {
		...actual,
		runFeedMigrationPreview: (...args: unknown[]) => runPreviewMock(...args)
	};
});

import PlaidSetupModal from './PlaidSetupModal.svelte';

describe('PlaidSetupModal', () => {
	beforeEach(() => {
		vi.clearAllMocks();
		HTMLDialogElement.prototype.showModal = vi.fn(function (this: HTMLDialogElement) {
			this.setAttribute('open', '');
		});
		HTMLDialogElement.prototype.close = vi.fn(function (this: HTMLDialogElement) {
			this.removeAttribute('open');
		});
		setPlaidFactoryForTests({
			create: (opts) => ({
				open: () => {
					opts.onSuccess('public-sandbox-xyz', {
						institution: { institution_id: 'ins_venmo', name: 'Venmo' }
					});
				}
			})
		});
	});

	it('launches Plaid Link, exchanges public token, renders account picker, and submits link-accounts', async () => {
		createLinkTokenMock.mockResolvedValue({ link_token: 'link-tok-1', expiration: '' });
		exchangeMock.mockResolvedValue({
			item: {
				id: 'item-uuid-1',
				plaid_item_id: 'plaid-item-1',
				institution_id: 'ins_venmo',
				institution_name: 'Venmo',
				status: 'active',
				last_sync_status: 'PENDING',
				created_at: new Date().toISOString(),
				accounts: []
			},
			accounts: [
				{
					id: 'pa-row-1',
					plaid_account_id: 'plaid-acct-venmo-1',
					budget_account_id: null,
					name: 'Venmo Balance',
					mask: '0000',
					account_type: 'depository',
					account_subtype: 'checking',
					suggested_type: 'checking',
					current_balance: '75.00',
					iso_currency_code: 'USD'
				}
			]
		});
		linkAccountsMock.mockResolvedValue({ workflow_id: 'plaid-sync-wf-1', status: 'accepted' });

		const onLinked = vi.fn();
		const { getByTestId } = render(PlaidSetupModal, {
			props: {
				open: true,
				existingAccounts: [],
				onClose: vi.fn(),
				onLinked
			}
		});

		await waitFor(() => {
			expect(getByTestId('plaid-picker-row-plaid-acct-venmo-1')).toBeTruthy();
		});

		await fireEvent.click(getByTestId('plaid-link-submit-btn'));
		await waitFor(() => {
			expect(linkAccountsMock).toHaveBeenCalledWith('item-uuid-1', [
				expect.objectContaining({
					plaid_account_id: 'plaid-acct-venmo-1',
					type: 'checking'
				})
			]);
			expect(onLinked).toHaveBeenCalledWith(1, 'plaid-sync-wf-1');
		});
	});

	it('launches Update Mode when reconnectItem is provided and marks item reconnected', async () => {
		createLinkTokenMock.mockResolvedValue({ link_token: 'link-update-1', expiration: '' });
		markReconnectedMock.mockResolvedValue({ workflow_id: 'plaid-sync-wf-2', status: 'accepted' });

		const onReconnected = vi.fn();
		render(PlaidSetupModal, {
			props: {
				open: true,
				reconnectItem: {
					id: 'item-uuid-2',
					plaid_item_id: 'plaid-item-2',
					institution_id: 'ins_venmo',
					institution_name: 'Venmo',
					status: 'login_required',
					last_sync_status: 'ERROR',
					created_at: new Date().toISOString(),
					accounts: []
				},
				onClose: vi.fn(),
				onLinked: vi.fn(),
				onReconnected
			}
		});

		await waitFor(() => {
			expect(createLinkTokenMock).toHaveBeenCalledWith('item-uuid-2');
			expect(markReconnectedMock).toHaveBeenCalledWith('item-uuid-2');
			expect(onReconnected).toHaveBeenCalledWith('plaid-sync-wf-2');
		});
	});

	it('closes native dialog out of top layer while Plaid Link is open and reopens on completion', async () => {
		HTMLDialogElement.prototype.close = vi.fn(function (this: HTMLDialogElement) {
			this.removeAttribute('open');
			this.dispatchEvent(new Event('close'));
		});

		createLinkTokenMock.mockResolvedValue({ link_token: 'link-top-layer', expiration: '' });
		exchangeMock.mockResolvedValue({
			item: {
				id: 'item-tl-1',
				plaid_item_id: 'plaid-tl-1',
				institution_id: 'ins_venmo',
				institution_name: 'Venmo',
				status: 'active',
				last_sync_status: 'PENDING',
				created_at: new Date().toISOString(),
				accounts: []
			},
			accounts: []
		});

		let dialogOpenWhilePlaidOpen: boolean | null = null;
		let finishPlaidSuccess!: () => void;
		setPlaidFactoryForTests({
			create: (opts) => ({
				open: () => {
					const modal = document.querySelector('[data-testid="plaid-setup-modal"]') as HTMLDialogElement;
					dialogOpenWhilePlaidOpen = modal.hasAttribute('open');
					finishPlaidSuccess = () =>
						opts.onSuccess('public-top-layer', {
							institution: { institution_id: 'ins_venmo', name: 'Venmo' }
						});
				}
			})
		});

		const onClose = vi.fn();
		const { getByTestId } = render(PlaidSetupModal, {
			props: {
				open: true,
				existingAccounts: [],
				onClose,
				onLinked: vi.fn()
			}
		});

		await waitFor(() => expect(dialogOpenWhilePlaidOpen).not.toBeNull());
		expect(dialogOpenWhilePlaidOpen).toBe(false);
		expect(onClose).not.toHaveBeenCalled();

		finishPlaidSuccess();
		await waitFor(() => {
			const modal = getByTestId('plaid-setup-modal') as HTMLDialogElement;
			expect(modal.hasAttribute('open')).toBe(true);
		});
		expect(onClose).not.toHaveBeenCalled();
	});

	it('calls onClose when user cancels Plaid Link without completing', async () => {
		HTMLDialogElement.prototype.close = vi.fn(function (this: HTMLDialogElement) {
			this.removeAttribute('open');
			this.dispatchEvent(new Event('close'));
		});

		createLinkTokenMock.mockResolvedValue({ link_token: 'link-cancel', expiration: '' });
		setPlaidFactoryForTests({
			create: (opts) => ({
				open: () => {
					opts.onExit?.(null);
				}
			})
		});

		const onClose = vi.fn();
		render(PlaidSetupModal, {
			props: {
				open: true,
				existingAccounts: [],
				onClose,
				onLinked: vi.fn()
			}
		});

		await waitFor(() => expect(onClose).toHaveBeenCalledTimes(1));
	});

	it('logs full onExit metadata and renders error_code and link_session_id on Plaid Link error', async () => {
		createLinkTokenMock.mockResolvedValue({ link_token: 'link-err', expiration: '' });
		setPlaidFactoryForTests({
			create: (opts) => ({
				open: () => {
					opts.onEvent?.('SUBMIT_MFA', {
						link_session_id: 'sess-venmo-2',
						institution_id: 'ins_132083',
						mfa_type: 'questions'
					});
					opts.onExit?.(
						{
							error_type: 'INSTITUTION_ERROR',
							error_code: 'INSTITUTION_NOT_RESPONDING',
							error_message: 'institution failed mfa',
							display_message: "Couldn't connect to your institution"
						},
						{
							institution: { institution_id: 'ins_132083', name: 'Venmo - Personal' },
							status: 'requires_questions',
							link_session_id: 'sess-venmo-2',
							request_id: 'req-99'
						}
					);
				}
			})
		});

		const { getByTestId } = render(PlaidSetupModal, {
			props: {
				open: true,
				existingAccounts: [],
				onClose: vi.fn(),
				onLinked: vi.fn()
			}
		});

		await waitFor(() => {
			const alert = getByTestId('plaid-setup-error');
			expect(alert.textContent).toContain("Couldn't connect to your institution");
			expect(alert.textContent).toContain('INSTITUTION_NOT_RESPONDING');
			expect(alert.textContent).toContain('sess-venmo-2');
		});

		expect(logLinkEventMock).toHaveBeenCalledWith(
			expect.objectContaining({
				event_type: 'EVENT',
				event_name: 'SUBMIT_MFA',
				link_session_id: 'sess-venmo-2',
				mfa_type: 'questions'
			})
		);
		expect(logLinkEventMock).toHaveBeenCalledWith(
			expect.objectContaining({
				event_type: 'EXIT',
				link_session_id: 'sess-venmo-2',
				status: 'requires_questions',
				institution_id: 'ins_132083',
				error_code: 'INSTITUTION_NOT_RESPONDING',
				request_id: 'req-99'
			})
		);
	});

	it('allows migrating from a SimpleFIN-linked account with dry-run preview and replace_existing_feed', async () => {
		runPreviewMock.mockResolvedValue({
			target_provider: 'plaid',
			plaid_item_id: 'item-regions-1',
			previewed_at: new Date().toISOString(),
			accounts: [
				{
					source_account_id: 'pa-regions-chk',
					source_name: 'Regions Checking',
					budget_account_id: 'acct-sf-1',
					budget_account_name: 'Regions Checking (SimpleFIN)',
					current_provider: 'simplefin',
					app_balance: '500.00',
					provider_balance: '520.00',
					balance_delta: '20.00',
					balance_differs: true,
					latest_posted_date: '2026-11-17',
					effective_cutover_date: '2026-11-10',
					skipped_historical_count: 14,
					adopted_in_place_count: 2,
					settled_pending_count: 1,
					new_insert_count: 1,
					skipped_closed_month_count: 0,
					fetched_tx_count: 18,
					unmatched_old_pending: [],
					samples: []
				}
			]
		});
		linkAccountsMock.mockResolvedValue({ workflow_id: 'plaid-sync-wf-mig', status: 'accepted' });

		const onLinked = vi.fn();
		const { getByTestId } = render(PlaidSetupModal, {
			props: {
				open: true,
				isTrialMode: true,
				initialItem: {
					id: 'item-regions-1',
					plaid_item_id: 'plaid-item-regions',
					institution_id: 'ins_regions',
					institution_name: 'Regions Bank',
					status: 'active',
					last_sync_status: 'PENDING',
					created_at: new Date().toISOString(),
					accounts: [
						{
							id: 'pa-row-regions',
							plaid_account_id: 'pa-regions-chk',
							budget_account_id: null,
							name: 'Regions Checking',
							mask: '4321',
							account_type: 'depository',
							account_subtype: 'checking',
							suggested_type: 'checking',
							current_balance: '520.00',
							iso_currency_code: 'USD'
						}
					]
				},
				existingAccounts: [
					{
						id: 'acct-sf-1',
						name: 'Regions Checking (SimpleFIN)',
						type: 'checking',
						currentBalance: 500,
						isOnBudget: true,
						cardMode: 'PAY_IN_FULL',
						aprPercentage: 0,
						externalAccountId: 'sf-regions-1',
						syncProvider: 'simplefin',
						initialDebtBaseline: 0,
						statementDueDay: null,
						debtPayoffCategoryId: null
					}
				],
				onClose: vi.fn(),
				onLinked
			}
		});

		await waitFor(() => {
			expect(getByTestId('plaid-trial-notice')).toBeTruthy();
			expect(getByTestId('plaid-budget-select-pa-regions-chk')).toBeTruthy();
		});

		const select = getByTestId('plaid-budget-select-pa-regions-chk') as HTMLSelectElement;
		await fireEvent.change(select, { target: { value: 'acct-sf-1' } });

		await fireEvent.click(getByTestId('plaid-dry-run-btn'));
		await waitFor(() => {
			expect(getByTestId('migration-preview-panel')).toBeTruthy();
			expect(getByTestId('migration-preview-account-pa-regions-chk').textContent).toContain(
				'2026-11-10'
			);
		});

		await fireEvent.click(getByTestId('migration-preview-commit-btn'));
		await waitFor(() => {
			expect(linkAccountsMock).toHaveBeenCalledWith(
				'item-regions-1',
				[
					expect.objectContaining({
						plaid_account_id: 'pa-regions-chk',
						budget_account_id: 'acct-sf-1',
						type: 'checking'
					})
				],
				expect.objectContaining({ replace_existing_feed: true })
			);
			expect(onLinked).toHaveBeenCalledWith(1, 'plaid-sync-wf-mig');
		});
	});
});

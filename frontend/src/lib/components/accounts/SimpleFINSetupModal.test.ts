import { fireEvent, render, waitFor } from '@testing-library/svelte';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { SimpleFINDiscoveredAccount, SimpleFINClaimResult, WorkflowStatus } from '$lib/api/simplefin';

const { claimMock, discoverMock, linkMock, runPreviewMock } = vi.hoisted(() => ({
	claimMock: vi.fn<
		(
			token: string,
			onProgress?: (status: WorkflowStatus<SimpleFINClaimResult>) => void
		) => Promise<SimpleFINDiscoveredAccount[]>
	>(),
	discoverMock: vi.fn<
		(onProgress?: (status: WorkflowStatus<SimpleFINClaimResult>) => void) => Promise<
			SimpleFINDiscoveredAccount[]
		>
	>(),
	linkMock: vi.fn(),
	runPreviewMock: vi.fn()
}));

vi.mock('$lib/api/simplefin', () => ({
	claimSimpleFINToken: (...args: Parameters<typeof claimMock>) => claimMock(...args),
	discoverSimpleFINAccounts: (...args: Parameters<typeof discoverMock>) => discoverMock(...args),
	linkSimpleFINAccounts: (...args: unknown[]) => linkMock(...args)
}));

vi.mock('$lib/api/migration', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/migration')>('$lib/api/migration');
	return {
		...actual,
		runFeedMigrationPreview: (...args: unknown[]) => runPreviewMock(...args)
	};
});

import SimpleFINSetupModal from './SimpleFINSetupModal.svelte';

const VALID_TOKEN = btoa('https://beta-bridge.simplefin.org/simplefin/claim/test-token-123');

describe('SimpleFINSetupModal', () => {
	const originalClipboardDescriptor = Object.getOwnPropertyDescriptor(navigator, 'clipboard');

	beforeAll(() => {
		HTMLDialogElement.prototype.showModal = function () {
			this.setAttribute('open', '');
		};
		HTMLDialogElement.prototype.close = function () {
			this.removeAttribute('open');
			this.dispatchEvent(new Event('close'));
		};
	});

	beforeEach(() => {
		claimMock.mockReset();
		discoverMock.mockReset();
		linkMock.mockReset();
	});

	afterEach(() => {
		if (originalClipboardDescriptor) {
			Object.defineProperty(navigator, 'clipboard', originalClipboardDescriptor);
		} else {
			delete (navigator as unknown as Record<string, unknown>).clipboard;
		}
	});

	it('shows an expanded walkthrough with external SimpleFIN links on first-time connect', () => {
		const { getByTestId } = render(SimpleFINSetupModal, {
			props: {
				open: true,
				isDemoMode: false,
				isConnected: false,
				onClose: vi.fn(),
				onLinked: vi.fn()
			}
		});

		const guide = getByTestId('simplefin-guide') as HTMLDetailsElement;
		expect(guide.open).toBe(true);

		const createLink = getByTestId('open-simplefin-create') as HTMLAnchorElement;
		expect(createLink.getAttribute('href')).toBe('https://beta-bridge.simplefin.org/simplefin/create');
		expect(createLink.getAttribute('target')).toBe('_blank');
		expect(createLink.getAttribute('rel')).toBe('noopener noreferrer');

		const homeLink = getByTestId('open-simplefin-home') as HTMLAnchorElement;
		expect(homeLink.getAttribute('href')).toBe('https://beta-bridge.simplefin.org/');
	});

	it('prioritizes discovering accounts and collapses new-token setup when already connected', () => {
		const { getByTestId, getByRole } = render(SimpleFINSetupModal, {
			props: {
				open: true,
				isDemoMode: false,
				isConnected: true,
				onClose: vi.fn(),
				onLinked: vi.fn()
			}
		});

		expect(getByRole('heading', { level: 1 }).textContent).toContain('Manage SimpleFIN Bridge');
		expect(getByTestId('discover-existing-simplefin')).toBeTruthy();

		const reconnectSection = getByTestId('reconnect-token-section') as HTMLDetailsElement;
		expect(reconnectSection.open).toBe(false);

		const guide = getByTestId('simplefin-guide') as HTMLDetailsElement;
		expect(guide.open).toBe(false);

		const quickLink = getByTestId('reconnect-simplefin-create') as HTMLAnchorElement;
		expect(quickLink.getAttribute('href')).toBe('https://beta-bridge.simplefin.org/simplefin/create');
	});

	it('blocks real token entry in Demo Mode and allows exiting Demo Mode', async () => {
		const onExitDemoMode = vi.fn().mockResolvedValue(undefined);
		const { getByTestId, queryByLabelText } = render(SimpleFINSetupModal, {
			props: {
				open: true,
				isDemoMode: true,
				onClose: vi.fn(),
				onLinked: vi.fn(),
				onExitDemoMode
			}
		});

		expect(getByTestId('simplefin-demo-blocked')).toBeTruthy();
		expect(queryByLabelText('SimpleFIN Setup Token')).toBeNull();

		await fireEvent.click(getByTestId('exit-demo-mode-btn'));
		expect(onExitDemoMode).toHaveBeenCalledTimes(1);
	});

	it('validates invalid pasted URLs client-side without calling the claim API', async () => {
		const { getByLabelText, getByTestId, queryByTestId } = render(SimpleFINSetupModal, {
			props: {
				open: true,
				isDemoMode: false,
				isConnected: false,
				onClose: vi.fn(),
				onLinked: vi.fn()
			}
		});

		const textarea = getByLabelText('SimpleFIN Setup Token') as HTMLTextAreaElement;
		expect(textarea.getAttribute('aria-invalid')).toBe('false');

		await fireEvent.input(textarea, {
			target: { value: 'https://beta-bridge.simplefin.org/simplefin/create' }
		});
		await fireEvent.blur(textarea);

		expect(textarea.getAttribute('aria-invalid')).toBe('true');
		expect(textarea.getAttribute('aria-describedby')).toContain('sf-token-error');
		expect(getByTestId('sf-token-error').textContent).toContain('web link');

		await fireEvent.click(getByTestId('claim-token-btn'));
		expect(claimMock).not.toHaveBeenCalled();

		await fireEvent.input(textarea, { target: { value: VALID_TOKEN } });
		expect(textarea.getAttribute('aria-invalid')).toBe('false');
		expect(queryByTestId('sf-token-error')).toBeNull();
		expect(getByTestId('token-valid-indicator')).toBeTruthy();
	});

	it('supports one-click clipboard Paste and handles denied clipboard access gracefully', async () => {
		const readText = vi.fn().mockResolvedValueOnce(VALID_TOKEN).mockRejectedValueOnce(new Error('denied'));
		Object.defineProperty(navigator, 'clipboard', {
			value: { readText },
			configurable: true
		});

		const { getByLabelText, getByTestId, getByText } = render(SimpleFINSetupModal, {
			props: {
				open: true,
				isDemoMode: false,
				isConnected: false,
				onClose: vi.fn(),
				onLinked: vi.fn()
			}
		});

		await fireEvent.click(getByTestId('paste-token-btn'));
		const textarea = getByLabelText('SimpleFIN Setup Token') as HTMLTextAreaElement;
		await waitFor(() => {
			expect(textarea.value).toBe(VALID_TOKEN);
			expect(getByTestId('token-valid-indicator')).toBeTruthy();
		});

		await fireEvent.click(getByTestId('paste-token-btn'));
		await waitFor(() => {
			expect(getByText(/Clipboard access was blocked/)).toBeTruthy();
		});
	});

	it('translates rejected single-use token errors into a friendly recovery message', async () => {
		claimMock.mockRejectedValue(new Error('simplefin rejected the credentials'));

		const { getByLabelText, getByRole, getByTestId } = render(SimpleFINSetupModal, {
			props: {
				open: true,
				isDemoMode: false,
				isConnected: false,
				onClose: vi.fn(),
				onLinked: vi.fn()
			}
		});

		const textarea = getByLabelText('SimpleFIN Setup Token');
		await fireEvent.input(textarea, { target: { value: VALID_TOKEN } });
		await fireEvent.click(getByTestId('claim-token-btn'));

		await waitFor(() => {
			expect(getByRole('alert').textContent).toContain('single-use');
		});
	});

	it('requires explicit account types, lets users select accounts to link, and auto-triggers initial sync', async () => {
		const discovered: SimpleFINDiscoveredAccount[] = [
			{ id: 'ext-1', name: 'Chase Sapphire Reserve', currency: 'USD', balance: '-420.50' },
			{ id: 'ext-2', name: 'Primary Checking', currency: 'USD', balance: '2500.00' }
		];
		claimMock.mockImplementation(async (_token, onProgress) => {
			onProgress?.({
				workflow_id: 'wf-1',
				status: 'COMPLETED',
				result: {
					connection_id: 'ws-1',
					accounts: discovered,
					accounts_discovered: 2,
					warnings: ['Bank refresh pending for 1 institution']
				}
			});
			return discovered;
		});
		linkMock.mockResolvedValue(undefined);

		const onClose = vi.fn();
		const onLinked = vi.fn();
		const onTriggerSync = vi.fn();

		const { getByLabelText, getByTestId, getByText } = render(SimpleFINSetupModal, {
			props: {
				open: true,
				isDemoMode: false,
				isConnected: false,
				onClose,
				onLinked,
				onTriggerSync
			}
		});

		await fireEvent.input(getByLabelText('SimpleFIN Setup Token'), { target: { value: VALID_TOKEN } });
		await fireEvent.click(getByTestId('claim-token-btn'));

		await waitFor(() => {
			expect(getByText('Map Discovered Accounts')).toBeTruthy();
		});

		expect(getByText('Bank refresh pending for 1 institution')).toBeTruthy();
		const firstType = document.getElementById('type-0') as HTMLSelectElement;
		const secondType = document.getElementById('type-1') as HTMLSelectElement;
		expect(firstType.value).toBe('');
		expect(secondType.value).toBe('');

		const confirmBtn = getByTestId('confirm-link-btn') as HTMLButtonElement;
		expect(confirmBtn.disabled).toBe(true);
		expect(getByTestId('missing-account-type-hint')).toBeTruthy();

		// Uncheck Chase Sapphire Reserve and explicitly choose Checking for Primary Checking
		const firstCheckbox = getByLabelText('Include Chase Sapphire Reserve') as HTMLInputElement;
		await fireEvent.click(firstCheckbox);
		await fireEvent.change(secondType, { target: { value: 'checking' } });

		expect(confirmBtn.disabled).toBe(false);
		expect(confirmBtn.textContent?.trim()).toBe('Link 1 Account');

		await fireEvent.click(confirmBtn);

		await waitFor(() => {
			expect(linkMock).toHaveBeenCalledWith([
				{
					external_account_id: 'ext-2',
					name: 'Primary Checking',
					type: 'checking',
					card_mode: 'PAY_IN_FULL',
					balance: '2500.00'
				}
			]);
			expect(onLinked).toHaveBeenCalledWith(1);
			expect(onTriggerSync).toHaveBeenCalledTimes(1);
			expect(onClose).toHaveBeenCalledTimes(1);
		});
	});

	it('renders a helpful empty state when SimpleFIN returns 0 accounts', async () => {
		claimMock.mockResolvedValue([]);

		const { getByLabelText, getByTestId } = render(SimpleFINSetupModal, {
			props: {
				open: true,
				isDemoMode: false,
				isConnected: false,
				onClose: vi.fn(),
				onLinked: vi.fn()
			}
		});

		await fireEvent.input(getByLabelText('SimpleFIN Setup Token'), { target: { value: VALID_TOKEN } });
		await fireEvent.click(getByTestId('claim-token-btn'));

		await waitFor(() => {
			expect(getByTestId('simplefin-no-accounts')).toBeTruthy();
		});
		expect(getByTestId('open-simplefin-accounts').getAttribute('href')).toBe(
			'https://beta-bridge.simplefin.org/my-account'
		);
	});

	it('separates newly discovered accounts from already-linked accounts and submits only new ones', async () => {
		discoverMock.mockResolvedValue([
			{ id: 'ext-1', name: 'Existing Checking', currency: 'USD', balance: '2891.10' },
			{ id: 'ext-2', name: 'New Amex Gold', currency: 'USD', balance: '-145.20' }
		]);
		linkMock.mockResolvedValue(undefined);

		const onLinked = vi.fn();
		const onTriggerSync = vi.fn();
		const { getByTestId, getByText, getAllByTestId, queryByLabelText } = render(SimpleFINSetupModal, {
			props: {
				open: true,
				isDemoMode: false,
				isConnected: true,
				linkedExternalIds: ['ext-1'],
				onClose: vi.fn(),
				onLinked,
				onTriggerSync
			}
		});

		await fireEvent.click(getByTestId('discover-existing-simplefin'));

		await waitFor(() => {
			expect(getByText('Map Discovered Accounts')).toBeTruthy();
		});

		expect(discoverMock).toHaveBeenCalledTimes(1);
		expect(getByText('1 of 1 new accounts selected')).toBeTruthy();
		expect(getByText('$-145.20')).toBeTruthy();
		expect(queryByLabelText('Include Existing Checking')).toBeNull();
		expect(getAllByTestId('already-linked-account')).toHaveLength(1);
		expect(getByText('Existing Checking')).toBeTruthy();

		const newAccountType = document.getElementById('type-0') as HTMLSelectElement;
		await fireEvent.change(newAccountType, { target: { value: 'credit_card' } });

		const confirmBtn = getByTestId('confirm-link-btn');
		expect(confirmBtn.textContent?.trim()).toBe('Link 1 Account');
		await fireEvent.click(confirmBtn);

		await waitFor(() => {
			expect(linkMock).toHaveBeenCalledWith([
				{
					external_account_id: 'ext-2',
					name: 'New Amex Gold',
					type: 'credit_card',
					card_mode: 'PAY_IN_FULL',
					balance: '-145.20'
				}
			]);
			expect(onLinked).toHaveBeenCalledWith(1);
			expect(onTriggerSync).toHaveBeenCalledTimes(1);
		});
	});

	it('shows all-linked state with Check Again when every discovered account is already linked', async () => {
		discoverMock
			.mockResolvedValueOnce([
				{ id: 'ext-1', name: 'Existing Checking', currency: 'USD', balance: '500.00' }
			])
			.mockResolvedValueOnce([
				{ id: 'ext-1', name: 'Existing Checking', currency: 'USD', balance: '500.00' },
				{ id: 'ext-2', name: 'New Savings', currency: 'USD', balance: '1200.00' }
			]);

		const { getByTestId, getByText } = render(SimpleFINSetupModal, {
			props: {
				open: true,
				isDemoMode: false,
				isConnected: true,
				linkedExternalIds: ['ext-1'],
				onClose: vi.fn(),
				onLinked: vi.fn()
			}
		});

		await fireEvent.click(getByTestId('discover-existing-simplefin'));
		await waitFor(() => {
			expect(getByTestId('simplefin-all-linked')).toBeTruthy();
		});

		await fireEvent.click(getByTestId('check-again-btn'));
		await waitFor(() => {
			expect(getByText('1 of 1 new accounts selected')).toBeTruthy();
			expect(getByText('New Savings')).toBeTruthy();
		});
	});

	it('auto-discovers existing accounts on open when autoDiscover is true', async () => {
		discoverMock.mockResolvedValue([
			{ id: 'ext-2', name: 'New Savings', currency: 'USD', balance: '900.00' }
		]);

		const { getByText } = render(SimpleFINSetupModal, {
			props: {
				open: true,
				isDemoMode: false,
				isConnected: true,
				autoDiscover: true,
				onClose: vi.fn(),
				onLinked: vi.fn()
			}
		});

		await waitFor(() => {
			expect(discoverMock).toHaveBeenCalledTimes(1);
			expect(getByText('Map Discovered Accounts')).toBeTruthy();
		});
	});

	it('shows revoked-connection guidance when discoverSimpleFINAccounts fails with rejected credentials', async () => {
		discoverMock.mockRejectedValue(new Error('simplefin rejected the credentials'));

		const { getByTestId, getByRole } = render(SimpleFINSetupModal, {
			props: {
				open: true,
				isDemoMode: false,
				isConnected: true,
				onClose: vi.fn(),
				onLinked: vi.fn()
			}
		});

		await fireEvent.click(getByTestId('discover-existing-simplefin'));
		await waitFor(() => {
			const alertText = getByRole('alert').textContent ?? '';
			expect(alertText).toContain('revoked');
			expect(alertText).not.toContain('single-use');
		});
	});

	it('supports mapping onto an existing Plaid account with dry-run preview and replace_existing_feed', async () => {
		discoverMock.mockResolvedValue([
			{ id: 'sf-regions-new', name: 'Regions Checking', currency: 'USD', balance: '600.00' }
		]);
		runPreviewMock.mockResolvedValue({
			target_provider: 'simplefin',
			previewed_at: new Date().toISOString(),
			accounts: [
				{
					source_account_id: 'sf-regions-new',
					source_name: 'Regions Checking',
					budget_account_id: 'acct-plaid-1',
					budget_account_name: 'Regions Checking',
					current_provider: 'plaid',
					balance_differs: false,
					effective_cutover_date: '2026-11-12',
					skipped_historical_count: 5,
					adopted_in_place_count: 2,
					settled_pending_count: 0,
					new_insert_count: 1,
					skipped_closed_month_count: 0,
					fetched_tx_count: 8,
					unmatched_old_pending: [],
					samples: []
				}
			]
		});
		linkMock.mockResolvedValue(undefined);

		const onLinked = vi.fn();
		const onTriggerSync = vi.fn();
		const { getByTestId } = render(SimpleFINSetupModal, {
			props: {
				open: true,
				isDemoMode: false,
				isConnected: true,
				existingAccounts: [
					{
						id: 'acct-plaid-1',
						name: 'Regions Checking',
						type: 'checking',
						currentBalance: 600,
						isOnBudget: true,
						cardMode: 'PAY_IN_FULL',
						aprPercentage: 0,
						externalAccountId: null,
						plaidAccountId: 'pa-regions-1',
						syncProvider: 'plaid',
						initialDebtBaseline: 0,
						statementDueDay: null,
						debtPayoffCategoryId: null
					}
				],
				onClose: vi.fn(),
				onLinked,
				onTriggerSync
			}
		});

		await fireEvent.click(getByTestId('discover-existing-simplefin'));
		await waitFor(() => {
			expect(getByTestId('simplefin-budget-select-sf-regions-new')).toBeTruthy();
		});

		const select = getByTestId('simplefin-budget-select-sf-regions-new') as HTMLSelectElement;
		await fireEvent.change(select, { target: { value: 'acct-plaid-1' } });

		await fireEvent.click(getByTestId('simplefin-dry-run-btn'));
		await waitFor(() => {
			expect(getByTestId('migration-preview-panel')).toBeTruthy();
		});

		await fireEvent.click(getByTestId('migration-preview-commit-btn'));
		await waitFor(() => {
			expect(linkMock).toHaveBeenCalledWith(
				[
					expect.objectContaining({
						external_account_id: 'sf-regions-new',
						budget_account_id: 'acct-plaid-1',
						type: 'checking'
					})
				],
				expect.objectContaining({ replace_existing_feed: true })
			);
			expect(onLinked).toHaveBeenCalledWith(1);
		});
	});

	it('groups multi-wallet crypto institutions into a rollup by default, filters $0.00 wallets, and submits rollups payload', async () => {
		const coinbaseWallets = [
			{ id: 'cb-btc', name: 'BTC Wallet', currency: 'USD', balance: '1250.50', org_name: 'Coinbase', org_domain: 'coinbase.com' },
			{ id: 'cb-eth', name: 'ETH Wallet', currency: 'USD', balance: '500.25', org_name: 'Coinbase', org_domain: 'coinbase.com' },
			{ id: 'cb-sol', name: 'SOL Wallet', currency: 'USD', balance: '0.00', org_name: 'Coinbase', org_domain: 'coinbase.com' },
			{ id: 'cb-ada', name: 'ADA Wallet', currency: 'USD', balance: '0.00', org_name: 'Coinbase', org_domain: 'coinbase.com' },
			{ id: 'cb-dot', name: 'DOT Wallet', currency: 'USD', balance: '0.00', org_name: 'Coinbase', org_domain: 'coinbase.com' },
			{ id: 'cb-xrp', name: 'XRP Wallet', currency: 'USD', balance: '0.00', org_name: 'Coinbase', org_domain: 'coinbase.com' },
			{ id: 'cb-ltc', name: 'LTC Wallet', currency: 'USD', balance: '0.00', org_name: 'Coinbase', org_domain: 'coinbase.com' },
			{ id: 'cb-uni', name: 'UNI Wallet', currency: 'USD', balance: '0.00', org_name: 'Coinbase', org_domain: 'coinbase.com' },
			{ id: 'cb-link', name: 'LINK Wallet', currency: 'USD', balance: '0.00', org_name: 'Coinbase', org_domain: 'coinbase.com' },
			{ id: 'cb-avax', name: 'AVAX Wallet', currency: 'USD', balance: '0.00', org_name: 'Coinbase', org_domain: 'coinbase.com' },
			{ id: 'cb-atom', name: 'ATOM Wallet', currency: 'USD', balance: '0.00', org_name: 'Coinbase', org_domain: 'coinbase.com' }
		];
		discoverMock.mockResolvedValue(coinbaseWallets);
		linkMock.mockResolvedValue(undefined);
		const onLinked = vi.fn();

		const { getByTestId, queryByText } = render(SimpleFINSetupModal, {
			props: {
				open: true,
				isDemoMode: false,
				isConnected: true,
				onClose: vi.fn(),
				onLinked
			}
		});

		await fireEvent.click(getByTestId('discover-existing-simplefin'));
		await waitFor(() => {
			expect(getByTestId('rollup-card-coinbase.com')).toBeTruthy();
		});

		const hideZeroToggle = getByTestId('hide-zero-wallets-toggle') as HTMLInputElement;
		expect(hideZeroToggle.checked).toBe(true);
		const rollupType = getByTestId('rollup-type-coinbase.com') as HTMLSelectElement;
		expect(rollupType.value).toBe('crypto');
		expect(getByTestId('rollup-card-coinbase.com').textContent).toContain('$1750.75');

		// Expand wallet list: $0.00 wallets are hidden until filter is toggled off
		await fireEvent.click(getByTestId('rollup-expand-coinbase.com'));
		expect(queryByText('ATOM Wallet')).toBeNull();
		await fireEvent.click(hideZeroToggle);
		expect(queryByText('ATOM Wallet')).toBeTruthy();

		await fireEvent.click(getByTestId('confirm-link-btn'));
		await waitFor(() => {
			expect(linkMock).toHaveBeenCalledWith(
				[],
				expect.objectContaining({
					rollups: [
						expect.objectContaining({
							name: 'Coinbase',
							type: 'crypto',
							auto_enroll_org_key: 'coinbase.com',
							balance_only: true
						})
					]
				})
			);
			expect(onLinked).toHaveBeenCalledWith(1);
		});
	});

	it('allows carving out an individual wallet from a rollup into a 1:1 account', async () => {
		const wallets = [
			{ id: 'cb-1', name: 'BTC Wallet', currency: 'USD', balance: '100.00', org_name: 'Coinbase', org_domain: 'coinbase.com' },
			{ id: 'cb-2', name: 'ETH Wallet', currency: 'USD', balance: '200.00', org_name: 'Coinbase', org_domain: 'coinbase.com' },
			{ id: 'cb-3', name: 'USDC Wallet', currency: 'USD', balance: '50.00', org_name: 'Coinbase', org_domain: 'coinbase.com' },
			{ id: 'cb-4', name: 'SOL Wallet', currency: 'USD', balance: '25.00', org_name: 'Coinbase', org_domain: 'coinbase.com' },
			{ id: 'cb-5', name: 'ADA Wallet', currency: 'USD', balance: '10.00', org_name: 'Coinbase', org_domain: 'coinbase.com' }
		];
		discoverMock.mockResolvedValue(wallets);
		linkMock.mockResolvedValue(undefined);
		const onLinked = vi.fn();

		const { getByTestId } = render(SimpleFINSetupModal, {
			props: {
				open: true,
				isDemoMode: false,
				isConnected: true,
				onClose: vi.fn(),
				onLinked
			}
		});

		await fireEvent.click(getByTestId('discover-existing-simplefin'));
		await waitFor(() => {
			expect(getByTestId('rollup-card-coinbase.com')).toBeTruthy();
		});

		await fireEvent.click(getByTestId('rollup-expand-coinbase.com'));
		await fireEvent.change(getByTestId('wallet-mode-cb-3'), { target: { value: 'carve_out' } });

		// Carved-out wallet appears as a 1:1 mapping with #type-0
		const carvedType = document.getElementById('type-0') as HTMLSelectElement;
		await fireEvent.change(carvedType, { target: { value: 'checking' } });

		await fireEvent.click(getByTestId('confirm-link-btn'));
		await waitFor(() => {
			expect(linkMock).toHaveBeenCalledWith(
				[
					expect.objectContaining({
						external_account_id: 'cb-3',
						name: 'USDC Wallet',
						type: 'checking'
					})
				],
				expect.objectContaining({
					rollups: [
						expect.objectContaining({
							name: 'Coinbase',
							type: 'crypto',
							wallets: expect.arrayContaining([
								expect.objectContaining({ external_account_id: 'cb-1' }),
								expect.objectContaining({ external_account_id: 'cb-2' })
							])
						})
					]
				})
			);
			expect(onLinked).toHaveBeenCalledWith(2);
		});
	});
});

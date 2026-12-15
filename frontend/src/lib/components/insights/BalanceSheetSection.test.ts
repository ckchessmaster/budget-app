import { fireEvent, render, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import BalanceSheetSection from './BalanceSheetSection.svelte';
import type { BalanceSheetResponse } from '$lib/types/insights';

const { updateManualBalanceItemMock } = vi.hoisted(() => ({
	updateManualBalanceItemMock: vi.fn()
}));

vi.mock('$lib/api/insights', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/insights')>('$lib/api/insights');
	return {
		...actual,
		updateManualBalanceItem: (...args: unknown[]) => updateManualBalanceItemMock(...args)
	};
});

const baseBalanceSheet: BalanceSheetResponse = {
	asOfDate: '2026-12-15',
	timeframe: { preset: 'YTD', startDate: '2026-01-01', endDate: '2026-12-15' },
	summary: {
		cashTotal: 12750,
		investmentTotal: 68500,
		manualAssetsTotal: 444500,
		illiquidAssetsTotal: 444500,
		creditCardDebtTotal: 645.2,
		loanDebtTotal: 279200,
		linkedLoanDebtTotal: 279200,
		manualLiabilitiesTotal: 3500,
		totalAssets: 525750,
		totalDebt: 283345.2,
		totalNetWorth: 242404.8
	},
	cashAccounts: [
		{
			id: 'cash-1',
			name: 'Demo Checking',
			type: 'checking',
			currentBalance: 12750,
			syncProvider: 'simplefin',
			isOnBudget: true
		}
	],
	investmentAccounts: [
		{
			id: 'inv-1',
			name: 'Demo 401(k)',
			type: 'investment',
			currentBalance: 68500,
			syncProvider: 'simplefin',
			isOnBudget: false
		}
	],
	manualAssets: [
		{
			id: 'asset-home',
			name: 'Primary Home',
			category: 'REAL_ESTATE',
			currentValue: 420000,
			linkedLoan: {
				accountId: 'loan-mort',
				accountName: 'Demo Mortgage',
				syncProvider: 'simplefin',
				loanBalance: 265000
			},
			netEquity: 155000,
			lastValuedAt: '2026-11-27T00:00:00Z',
			daysSinceValued: 18,
			isStale: false,
			updatedAt: '2026-11-27T00:00:00Z'
		},
		{
			id: 'asset-car',
			name: 'Family Vehicle',
			category: 'VEHICLE',
			currentValue: 24500,
			linkedLoan: {
				accountId: 'loan-auto',
				accountName: 'Demo Auto Loan',
				syncProvider: 'simplefin',
				loanBalance: 14200
			},
			netEquity: 10300,
			lastValuedAt: '2026-08-22T00:00:00Z',
			daysSinceValued: 115,
			isStale: true,
			updatedAt: '2026-08-22T00:00:00Z'
		}
	],
	creditCards: [
		{
			id: 'cc-1',
			name: 'Everyday Rewards',
			type: 'credit_card',
			balance: -645.2,
			debtAmount: 645.2,
			syncProvider: 'simplefin',
			isOnBudget: true,
			aprPercentage: 0,
			linkedAssetId: null
		}
	],
	loans: [
		{
			id: 'loan-mort',
			name: 'Demo Mortgage',
			type: 'loan',
			balance: -265000,
			debtAmount: 265000,
			syncProvider: 'simplefin',
			isOnBudget: false,
			aprPercentage: 5.85,
			linkedAssetId: 'asset-home',
			linkedAssetName: 'Primary Home'
		},
		{
			id: 'loan-auto',
			name: 'Demo Auto Loan',
			type: 'loan',
			balance: -14200,
			debtAmount: 14200,
			syncProvider: 'simplefin',
			isOnBudget: false,
			aprPercentage: 4.9,
			linkedAssetId: 'asset-car',
			linkedAssetName: 'Family Vehicle'
		}
	],
	manualLiabilities: [
		{
			id: 'liab-1',
			name: 'Family Loan',
			category: 'OTHER_LIABILITY',
			currentValue: 3500,
			lastValuedAt: '2026-11-20T00:00:00Z',
			daysSinceValued: 25,
			isStale: false,
			updatedAt: '2026-11-20T00:00:00Z'
		}
	],
	availableLoans: [],
	trajectory: []
};

describe('BalanceSheetSection', () => {
	beforeEach(() => {
		vi.clearAllMocks();
	});

	it('displays paired gross/loan/net equity, unified debt grouping with linked badges, and stale valuation nudge', async () => {
		const onUpdated = vi.fn();
		updateManualBalanceItemMock.mockResolvedValue({});

		const { getByTestId, queryByTestId } = render(BalanceSheetSection, {
			props: {
				balanceSheet: baseBalanceSheet,
				canEdit: true,
				onAddManualItem: vi.fn(),
				onEditManualItem: vi.fn(),
				onUpdated
			}
		});

		// Paired equity on Primary Home
		expect(getByTestId('paired-equity-grid-asset-home').textContent).toContain('$420,000.00');
		expect(getByTestId('paired-equity-grid-asset-home').textContent).toContain('$265,000.00');
		expect(getByTestId('manual-asset-equity-asset-home').textContent?.trim()).toBe('$155,000.00');

		// Unified Debt column shows cards, loans with Linked badge, and manual liabilities
		expect(getByTestId('balance-sheet-debt-col').textContent).toContain('Everyday Rewards');
		expect(getByTestId('loan-linked-badge-loan-mort').textContent).toContain('Linked to Primary Home');
		expect(getByTestId('balance-sheet-debt-col').textContent).toContain('Family Loan');
		expect(getByTestId('balance-sheet-debt-total').textContent?.trim()).toBe('$283,345.20');

		// Stale badge only on >90-day item
		expect(queryByTestId('stale-badge-asset-home')).toBeNull();
		expect(getByTestId('stale-badge-asset-car').textContent).toContain('Updated 115 days ago');

		// Inline refresh updates value + confirmValuation
		await fireEvent.click(getByTestId('inline-refresh-btn-asset-car'));
		const input = getByTestId('inline-refresh-input-asset-car') as HTMLInputElement;
		await fireEvent.input(input, { target: { value: '23000' } });
		await fireEvent.click(getByTestId('inline-refresh-save-asset-car'));

		await waitFor(() => {
			expect(updateManualBalanceItemMock).toHaveBeenCalledWith('asset-car', {
				currentValue: 23000,
				confirmValuation: true
			});
			expect(onUpdated).toHaveBeenCalledTimes(1);
		});
	});

	it('hides edit and add controls in ReadOnly mode', () => {
		const { queryByTestId } = render(BalanceSheetSection, {
			props: {
				balanceSheet: baseBalanceSheet,
				canEdit: false,
				onAddManualItem: vi.fn(),
				onEditManualItem: vi.fn(),
				onUpdated: vi.fn()
			}
		});

		expect(queryByTestId('add-manual-item-btn')).toBeNull();
		expect(queryByTestId('inline-refresh-btn-asset-car')).toBeNull();
		expect(queryByTestId('edit-manual-item-btn-asset-home')).toBeNull();
	});
});

import { fireEvent, render, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type {
	BalanceSheetResponse,
	DriftAndMerchantsResponse,
	InsightsPulse
} from '$lib/types/insights';

const {
	gotoMock,
	authState,
	workspaceState,
	demoState,
	fetchInsightsPulseMock,
	fetchBalanceSheetMock,
	fetchDebtPaydownMock,
	fetchDriftAndMerchantsMock
} = vi.hoisted(() => ({
	gotoMock: vi.fn(),
	authState: {
		isAuthenticated: true,
		canAccessOffline: false,
		ready: vi.fn().mockResolvedValue(undefined)
	},
	workspaceState: {
		activeWorkspaceId: 'ws-1',
		canEdit: true
	},
	demoState: {
		dataVersion: 1
	},
	fetchInsightsPulseMock: vi.fn(),
	fetchBalanceSheetMock: vi.fn(),
	fetchDebtPaydownMock: vi.fn(),
	fetchDriftAndMerchantsMock: vi.fn()
}));

vi.mock('$app/navigation', () => ({ goto: gotoMock }));
vi.mock('$lib/stores/auth.svelte', () => ({ auth: authState }));
vi.mock('$lib/stores/workspace.svelte', () => ({ workspace: workspaceState }));
vi.mock('$lib/stores/demo.svelte', () => ({ demo: demoState }));
vi.mock('$lib/api/insights', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/insights')>('$lib/api/insights');
	return {
		...actual,
		fetchInsightsPulse: (...args: unknown[]) => fetchInsightsPulseMock(...args),
		fetchBalanceSheet: (...args: unknown[]) => fetchBalanceSheetMock(...args),
		fetchDebtPaydown: (...args: unknown[]) => fetchDebtPaydownMock(...args),
		fetchDriftAndMerchants: (...args: unknown[]) => fetchDriftAndMerchantsMock(...args)
	};
});

import InsightsPage from './+page.svelte';

function makePulse(preset: InsightsPulse['timeframe']['preset'], ratePct: number): InsightsPulse {
	return {
		timeframe: { preset, startDate: '2026-01-01', endDate: '2026-12-15' },
		asOfDate: '2026-12-15',
		accountCount: 3,
		manualItemCount: 1,
		netWorth: {
			totalNetWorth: 18500,
			totalAssets: 22000,
			totalDebt: 3500,
			momAvailable: false,
			momChangeAmount: null,
			momChangePct: null,
			priorMonthNetWorth: null,
			priorSnapshotMonth: null
		},
		liquidAssets: {
			total: 22000,
			liquidCash: 10000,
			investments: 12000,
			accountCount: 2
		},
		totalDebt: {
			total: 3500,
			creditCardDebt: 500,
			loanDebt: 3000,
			manualLiabilitiesDebt: 0,
			debtAccountCount: 1
		},
		savingsRate: {
			available: true,
			ratePct,
			totalSaved: 2000,
			netSinkingFundAdditions: 1000,
			investmentContributions: 500,
			debtPrincipalPaid: 500,
			totalNetIncome: 10000
		},
		emergencyRunway: {
			status: 'READY',
			runwayMonths: 4.0,
			emergencyFundBalance: 4000,
			unallocatedLiquidCash: 4000,
			totalRunwayCash: 8000,
			bareBonesMonthlyBurn: 2000,
			essentialCategoryCount: 2
		},
		essentialCategories: []
	};
}

function makeBalanceSheet(preset: InsightsPulse['timeframe']['preset']): BalanceSheetResponse {
	return {
		asOfDate: '2026-12-15',
		timeframe: { preset, startDate: '2026-01-01', endDate: '2026-12-15' },
		summary: {
			cashTotal: 10000,
			investmentTotal: 12000,
			manualAssetsTotal: 0,
			illiquidAssetsTotal: 0,
			creditCardDebtTotal: 500,
			loanDebtTotal: 3000,
			linkedLoanDebtTotal: 0,
			manualLiabilitiesTotal: 0,
			totalAssets: 22000,
			totalDebt: 3500,
			totalNetWorth: 18500
		},
		cashAccounts: [],
		investmentAccounts: [],
		manualAssets: [],
		creditCards: [],
		loans: [],
		manualLiabilities: [],
		availableLoans: [],
		trajectory: [
			{
				month: '2026-12-01',
				label: 'Current',
				cashTotal: 10000,
				investmentTotal: 12000,
				manualAssetsTotal: 0,
				totalAssets: 22000,
				totalDebt: 3500,
				netWorth: 18500,
				isLive: true
			}
		]
	};
}

function makeDriftAndMerchants(
	preset: InsightsPulse['timeframe']['preset']
): DriftAndMerchantsResponse {
	return {
		asOfDate: '2026-12-15',
		timeframe: { preset, startDate: '2026-01-01', endDate: '2026-12-15' },
		planDrift: {
			monthCount: preset === '3M' ? 3 : 12,
			chronicCount: 1,
			donorCount: 0,
			totalReallocated: 240,
			callouts: [
				{
					categoryId: 'cat-1',
					categoryName: 'Groceries',
					groupName: 'Everyday',
					exceededMonths: 5,
					budgetedMonths: 6,
					exceededPct: 83.3,
					avgMonthlyOverage: 240,
					netDriftDelta: 240
				}
			],
			categories: [
				{
					categoryId: 'cat-1',
					categoryName: 'Groceries',
					groupName: 'Everyday',
					originalPlanned: 3000,
					reallocationsIn: 240,
					reallocationsOut: 0,
					netDriftDelta: 240,
					effectiveTarget: 3240,
					actualSpent: 3200,
					budgetedMonths: 6,
					exceededMonths: 5,
					exceededPct: 83.3,
					avgMonthlyOverage: 240,
					isChronicDrift: true,
					isDonor: false
				}
			]
		},
		merchantSpend: {
			totalMerchantCount: 1,
			totalSpend: 120,
			splitPurchaseCount: 1,
			merchants: [
				{
					merchantKey: 'target',
					merchantName: 'Target',
					totalSpend: 120,
					transactionCount: 1,
					avgTransactionAmount: 120,
					splitTransactionCount: 1,
					receiptSplitCount: 1,
					isExpandable: true,
					categoryBreakdown: [
						{
							categoryId: 'cat-1',
							categoryName: 'Groceries',
							groupName: 'Everyday',
							amount: 120,
							sharePct: 100
						}
					]
				}
			]
		}
	};
}

describe('/insights page', () => {
	beforeEach(() => {
		vi.clearAllMocks();
		authState.isAuthenticated = true;
		workspaceState.canEdit = true;
		fetchDebtPaydownMock.mockResolvedValue({
			timeframe: { preset: 'YTD', startDate: '2026-01-01', endDate: '2026-12-15' },
			totalCurrentDebt: 0,
			totalPeriodPaid: 0,
			totalPeriodPlanned: 0,
			items: []
		});
	});

	it('loads YTD pulse, balance sheet, and drift/merchants on mount and updates all when switching timeframe presets', async () => {
		fetchInsightsPulseMock
			.mockResolvedValueOnce(makePulse('YTD', 20.0))
			.mockResolvedValueOnce(makePulse('3M', 32.5));
		fetchBalanceSheetMock
			.mockResolvedValueOnce(makeBalanceSheet('YTD'))
			.mockResolvedValueOnce(makeBalanceSheet('3M'));
		fetchDriftAndMerchantsMock
			.mockResolvedValueOnce(makeDriftAndMerchants('YTD'))
			.mockResolvedValueOnce(makeDriftAndMerchants('3M'));

		const { getByTestId } = render(InsightsPage);

		await waitFor(() => {
			expect(fetchInsightsPulseMock).toHaveBeenCalledWith({
				preset: 'YTD',
				startDate: undefined,
				endDate: undefined
			});
			expect(fetchBalanceSheetMock).toHaveBeenCalledWith({
				preset: 'YTD',
				startDate: undefined,
				endDate: undefined
			});
			expect(fetchDriftAndMerchantsMock).toHaveBeenCalledWith({
				preset: 'YTD',
				startDate: undefined,
				endDate: undefined
			});
			expect(getByTestId('kpi-savings-rate-value').textContent?.trim()).toBe('20.0%');
			expect(getByTestId('kpi-net-worth-value').textContent?.trim()).toBe('$18,500.00');
			expect(getByTestId('net-worth-trajectory-chart')).toBeTruthy();
			expect(getByTestId('balance-sheet-section')).toBeTruthy();
			expect(getByTestId('plan-drift-section')).toBeTruthy();
			expect(getByTestId('top-merchants-section')).toBeTruthy();
		});

		await fireEvent.click(getByTestId('timeframe-btn-3M'));

		await waitFor(() => {
			expect(fetchInsightsPulseMock).toHaveBeenCalledWith({
				preset: '3M',
				startDate: undefined,
				endDate: undefined
			});
			expect(fetchBalanceSheetMock).toHaveBeenCalledWith({
				preset: '3M',
				startDate: undefined,
				endDate: undefined
			});
			expect(fetchDriftAndMerchantsMock).toHaveBeenCalledWith({
				preset: '3M',
				startDate: undefined,
				endDate: undefined
			});
			expect(getByTestId('kpi-savings-rate-value').textContent?.trim()).toBe('32.5%');
			expect(getByTestId('kpi-net-worth-value').textContent?.trim()).toBe('$18,500.00');
		});
	});
});

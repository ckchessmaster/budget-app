import { fireEvent, render } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import KpiPulseGrid from './KpiPulseGrid.svelte';
import type { InsightsPulse } from '$lib/types/insights';

const basePulse: InsightsPulse = {
	timeframe: { preset: 'YTD', startDate: '2026-01-01', endDate: '2026-12-15' },
	asOfDate: '2026-12-15',
	accountCount: 4,
	manualItemCount: 0,
	netWorth: {
		totalNetWorth: 25400,
		totalAssets: 31400,
		totalDebt: 6000,
		momAvailable: true,
		momChangeAmount: 1200,
		momChangePct: 5.0,
		priorMonthNetWorth: 24200,
		priorSnapshotMonth: '2026-11-01'
	},
	liquidAssets: {
		total: 31400,
		liquidCash: 11400,
		investments: 20000,
		accountCount: 3
	},
	totalDebt: {
		total: 6000,
		creditCardDebt: 1500,
		loanDebt: 4500,
		manualLiabilitiesDebt: 0,
		debtAccountCount: 2
	},
	savingsRate: {
		available: true,
		ratePct: 24.5,
		totalSaved: 12250,
		netSinkingFundAdditions: 4000,
		investmentContributions: 6000,
		debtPrincipalPaid: 2250,
		totalNetIncome: 50000
	},
	emergencyRunway: {
		status: 'READY',
		runwayMonths: 3.4,
		emergencyFundBalance: 5000,
		unallocatedLiquidCash: 1800,
		totalRunwayCash: 6800,
		bareBonesMonthlyBurn: 2000,
		essentialCategoryCount: 2
	},
	essentialCategories: []
};

describe('KpiPulseGrid', () => {
	it('renders all 5 KPI cards with formatted metrics and MoM change badges', () => {
		const { getByTestId } = render(KpiPulseGrid, {
			props: {
				pulse: basePulse,
				canEdit: true,
				onOpenConfigureEssentials: vi.fn()
			}
		});

		expect(getByTestId('kpi-net-worth-value').textContent?.trim()).toBe('$25,400.00');
		expect(getByTestId('kpi-net-worth-mom').textContent).toContain('+$1,200.00');
		expect(getByTestId('kpi-net-worth-mom').textContent).toContain('+5.0%');
		expect(getByTestId('kpi-liquid-assets-value').textContent?.trim()).toBe('$31,400.00');
		expect(getByTestId('kpi-total-debt-value').textContent?.trim()).toBe('$6,000.00');
		expect(getByTestId('kpi-savings-rate-value').textContent?.trim()).toBe('24.5%');
		expect(getByTestId('kpi-emergency-runway-value').textContent?.trim()).toBe('3.4 Months');
	});

	it('labels the runway breakdown as Savings Funds', () => {
		const { container } = render(KpiPulseGrid, {
			props: {
				pulse: basePulse,
				canEdit: true,
				onOpenConfigureEssentials: vi.fn()
			}
		});

		expect(container.textContent).toContain('Savings Funds $5,000.00');
		expect(container.textContent).toContain('Unallocated $1,800.00');
		expect(container.textContent).not.toContain('Emergency Fund');
	});

	it('renders graceful empty states for missing history, zero income, and unconfigured essentials', async () => {
		const onOpenConfigureEssentials = vi.fn();
		const { getByTestId, getByText } = render(KpiPulseGrid, {
			props: {
				pulse: {
					...basePulse,
					netWorth: {
						...basePulse.netWorth,
						momAvailable: false,
						momChangeAmount: null,
						momChangePct: null
					},
					savingsRate: {
						...basePulse.savingsRate,
						available: false,
						ratePct: null,
						totalNetIncome: 0
					},
					emergencyRunway: {
						...basePulse.emergencyRunway,
						status: 'NEEDS_ESSENTIALS',
						runwayMonths: null,
						essentialCategoryCount: 0
					}
				},
				canEdit: true,
				onOpenConfigureEssentials
			}
		});

		expect(getByTestId('kpi-net-worth-mom-empty').textContent).toContain('Not enough history yet');
		expect(getByTestId('kpi-savings-rate-empty').textContent?.trim()).toBe('—');
		expect(getByText('Tag essential categories to calculate runway.')).toBeTruthy();

		await fireEvent.click(getByTestId('runway-configure-cta-btn'));
		expect(onOpenConfigureEssentials).toHaveBeenCalledTimes(1);
	});

	it('includes manual liabilities in Total Debt breakdown when present', () => {
		const { getByTestId } = render(KpiPulseGrid, {
			props: {
				pulse: {
					...basePulse,
					manualItemCount: 1,
					totalDebt: {
						total: 9500,
						creditCardDebt: 1500,
						loanDebt: 4500,
						manualLiabilitiesDebt: 3500,
						debtAccountCount: 3
					}
				},
				canEdit: true,
				onOpenConfigureEssentials: vi.fn()
			}
		});

		expect(getByTestId('kpi-card-total-debt').textContent).toContain('Manual $3,500.00');
	});
});

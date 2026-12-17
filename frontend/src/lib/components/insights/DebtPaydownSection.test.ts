import { fireEvent, render } from '@testing-library/svelte';
import { describe, expect, it } from 'vitest';
import DebtPaydownSection from './DebtPaydownSection.svelte';
import type { DebtPaydownResponse } from '$lib/types/insights';

const baseTimeframe = {
	preset: '3M' as const,
	startDate: '2026-02-01',
	endDate: '2026-04-30',
	monthCount: 3
};

describe('DebtPaydownSection', () => {
	it('renders empty state with link to /accounts when no debts are linked', () => {
		const debtPaydown: DebtPaydownResponse = {
			timeframe: baseTimeframe,
			totalCurrentDebt: 0,
			totalPeriodPaid: 0,
			totalPeriodPlanned: 0,
			items: []
		};

		const { getByText, getByRole } = render(DebtPaydownSection, {
			props: { debtPaydown, presetLabel: '3M' }
		});

		expect(getByText('No debt accounts linked to budget categories yet')).toBeTruthy();
		const link = getByRole('link', { name: 'Link Debt on Accounts' });
		expect(link.getAttribute('href')).toBe('/accounts');
	});

	it('renders linked debt cards, payoff estimate, and account filter pills', async () => {
		const debtPaydown: DebtPaydownResponse = {
			timeframe: baseTimeframe,
			totalCurrentDebt: 11276,
			totalPeriodPaid: 1400,
			totalPeriodPlanned: 1400,
			items: [
				{
					accountId: 'loan-1',
					accountName: 'Subaru Loan',
					accountType: 'loan',
					cardMode: 'PAY_IN_FULL',
					syncProvider: 'manual',
					categoryId: 'cat-1',
					categoryName: 'Auto Loan',
					groupName: 'Debt',
					aprPercentage: 4.9,
					currentDebt: 7276,
					initialBaseline: 10000,
					paidOffAmount: 2724,
					paidOffPct: 27.2,
					periodBalanceChange: -724,
					periodTotalPlanned: 800,
					periodTotalPaid: 850,
					averageMonthlyPayment: 425,
					estimatedPayoffMonths: 18,
					estimatedPayoffDate: '2027-10',
					payoffStatus: 'ON_TRACK',
					series: [
						{
							month: '2026-02',
							label: "Feb '26",
							balanceOwed: 8000,
							plannedPayment: 400,
							actualPayment: 400,
							hasSnapshot: true,
							isLive: false
						},
						{
							month: '2026-03',
							label: "Mar '26",
							balanceOwed: 7600,
							plannedPayment: 400,
							actualPayment: 450,
							hasSnapshot: true,
							isLive: false
						},
						{
							month: '2026-04',
							label: "Apr '26",
							balanceOwed: 7276,
							plannedPayment: 0,
							actualPayment: 0,
							hasSnapshot: true,
							isLive: true
						}
					]
				},
				{
					accountId: 'card-1',
					accountName: 'Chase Sapphire',
					accountType: 'credit_card',
					cardMode: 'DEBT_PAYDOWN',
					syncProvider: 'manual',
					categoryId: 'cat-2',
					categoryName: 'Card Payoff',
					groupName: 'Debt',
					aprPercentage: 24.0,
					currentDebt: 4000,
					initialBaseline: 5000,
					paidOffAmount: 1000,
					paidOffPct: 20,
					periodBalanceChange: -300,
					periodTotalPlanned: 600,
					periodTotalPaid: 550,
					averageMonthlyPayment: 50,
					estimatedPayoffMonths: null,
					estimatedPayoffDate: null,
					payoffStatus: 'PAYMENT_BELOW_INTEREST',
					series: [
						{
							month: '2026-02',
							label: "Feb '26",
							balanceOwed: 4300,
							plannedPayment: 200,
							actualPayment: 200,
							hasSnapshot: true,
							isLive: false
						},
						{
							month: '2026-03',
							label: "Mar '26",
							balanceOwed: 4150,
							plannedPayment: 200,
							actualPayment: 200,
							hasSnapshot: true,
							isLive: false
						},
						{
							month: '2026-04',
							label: "Apr '26",
							balanceOwed: 4000,
							plannedPayment: 200,
							actualPayment: 150,
							hasSnapshot: true,
							isLive: true
						}
					]
				}
			]
		};

		const { getByTestId, queryByTestId, getByRole, getByText } = render(DebtPaydownSection, {
			props: { debtPaydown, presetLabel: '3M' }
		});

		expect(getByTestId('debt-paydown-card-loan-1')).toBeTruthy();
		expect(getByTestId('debt-paydown-card-card-1')).toBeTruthy();
		expect(getByText('Payment below monthly interest')).toBeTruthy();

		// Filter to Subaru Loan only
		await fireEvent.click(getByRole('button', { name: 'Subaru Loan' }));
		expect(getByTestId('debt-paydown-card-loan-1')).toBeTruthy();
		expect(queryByTestId('debt-paydown-card-card-1')).toBeNull();
	});
});

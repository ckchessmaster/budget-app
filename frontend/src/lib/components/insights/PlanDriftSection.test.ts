import { fireEvent, render } from '@testing-library/svelte';
import { describe, expect, it } from 'vitest';
import PlanDriftSection from './PlanDriftSection.svelte';
import type { PlanDriftSummary } from '$lib/types/insights';

const sampleDrift: PlanDriftSummary = {
	monthCount: 6,
	chronicCount: 1,
	donorCount: 1,
	totalReallocated: 1200,
	callouts: [
		{
			categoryId: 'cat-groceries',
			categoryName: 'Groceries',
			groupName: 'Everyday',
			exceededMonths: 5,
			budgetedMonths: 6,
			exceededPct: 83.3,
			avgMonthlyOverage: 240,
			netDriftDelta: 1200
		}
	],
	categories: [
		{
			categoryId: 'cat-groceries',
			categoryName: 'Groceries',
			groupName: 'Everyday',
			originalPlanned: 3600,
			reallocationsIn: 1200,
			reallocationsOut: 0,
			netDriftDelta: 1200,
			effectiveTarget: 4800,
			actualSpent: 4750,
			budgetedMonths: 6,
			exceededMonths: 5,
			exceededPct: 83.3,
			avgMonthlyOverage: 240,
			isChronicDrift: true,
			isDonor: false
		},
		{
			categoryId: 'cat-dining',
			categoryName: 'Dining Out',
			groupName: 'Everyday',
			originalPlanned: 2400,
			reallocationsIn: 0,
			reallocationsOut: 1200,
			netDriftDelta: -1200,
			effectiveTarget: 1200,
			actualSpent: 1100,
			budgetedMonths: 6,
			exceededMonths: 1,
			exceededPct: 16.7,
			avgMonthlyOverage: 50,
			isChronicDrift: false,
			isDonor: true
		}
	]
};

describe('PlanDriftSection', () => {
	it('preserves original planned baseline alongside effective target, actual spent, net drift delta, and chronic callout', () => {
		const { getByTestId, queryByTestId } = render(PlanDriftSection, {
			props: { planDrift: sampleDrift }
		});

		const callout = getByTestId('chronic-callout-cat-groceries');
		expect(callout.textContent).toContain('Groceries exceeded original plan in');
		expect(callout.textContent).toContain('5 of 6 months');
		expect(callout.textContent).toContain('+$240/mo');

		const grocRow = getByTestId('plan-drift-row-cat-groceries');
		expect(grocRow.textContent).toContain('$3,600.00');
		expect(grocRow.textContent).toContain('$4,800.00');
		expect(grocRow.textContent).toContain('$4,750.00');
		expect(grocRow.textContent).toContain('+$1,200.00');

		const diningRow = getByTestId('plan-drift-row-cat-dining');
		expect(diningRow.textContent).toContain('$2,400.00');
		expect(diningRow.textContent).toContain('$1,200.00');
		expect(diningRow.textContent).toContain('-$1,200.00');
		expect(queryByTestId('plan-drift-empty')).toBeNull();
	});

	it('filters rows by Chronic Drift and Donors pills and renders empty states', async () => {
		const { getByTestId, queryByTestId, rerender } = render(PlanDriftSection, {
			props: { planDrift: sampleDrift }
		});

		await fireEvent.click(getByTestId('drift-filter-chronic'));
		expect(getByTestId('plan-drift-row-cat-groceries')).toBeTruthy();
		expect(queryByTestId('plan-drift-row-cat-dining')).toBeNull();

		await fireEvent.click(getByTestId('drift-filter-donors'));
		expect(queryByTestId('plan-drift-row-cat-groceries')).toBeNull();
		expect(getByTestId('plan-drift-row-cat-dining')).toBeTruthy();

		await rerender({
			planDrift: {
				monthCount: 3,
				chronicCount: 0,
				donorCount: 0,
				totalReallocated: 0,
				callouts: [],
				categories: []
			}
		});
		expect(getByTestId('plan-drift-empty')).toBeTruthy();
	});
});

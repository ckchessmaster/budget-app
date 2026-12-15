import { fireEvent, render } from '@testing-library/svelte';
import { describe, expect, it } from 'vitest';
import TopMerchantsSection from './TopMerchantsSection.svelte';
import type { MerchantSpendSummary, TopMerchantRow } from '$lib/types/insights';

function makeMerchant(idx: number, overrides: Partial<TopMerchantRow> = {}): TopMerchantRow {
	return {
		merchantKey: `merchant-${idx}`,
		merchantName: `Merchant ${idx}`,
		totalSpend: 100 - idx,
		transactionCount: 2,
		avgTransactionAmount: (100 - idx) / 2,
		splitTransactionCount: 0,
		receiptSplitCount: 0,
		isExpandable: false,
		categoryBreakdown: [
			{
				categoryId: `cat-${idx}`,
				categoryName: 'Shopping',
				groupName: 'Everyday',
				amount: 100 - idx,
				sharePct: 100
			}
		],
		...overrides
	};
}

describe('TopMerchantsSection', () => {
	it('expands multi-category split merchant breakdown without inflating parent transaction count', async () => {
		const summary: MerchantSpendSummary = {
			totalMerchantCount: 2,
			totalSpend: 320,
			splitPurchaseCount: 1,
			merchants: [
				makeMerchant(1, {
					merchantKey: 'target',
					merchantName: 'Target',
					totalSpend: 240,
					transactionCount: 2,
					avgTransactionAmount: 120,
					splitTransactionCount: 1,
					receiptSplitCount: 1,
					isExpandable: true,
					categoryBreakdown: [
						{
							categoryId: 'cat-groc',
							categoryName: 'Groceries',
							groupName: 'Everyday',
							amount: 160,
							sharePct: 66.7
						},
						{
							categoryId: 'cat-house',
							categoryName: 'Household',
							groupName: 'Home',
							amount: 80,
							sharePct: 33.3
						}
					]
				}),
				makeMerchant(2, {
					merchantKey: 'trader joes',
					merchantName: "Trader Joe's",
					totalSpend: 80,
					transactionCount: 1,
					avgTransactionAmount: 80,
					isExpandable: false
				})
			]
		};

		const { getByTestId, queryByTestId } = render(TopMerchantsSection, {
			props: { merchantSpend: summary }
		});

		const targetRow = getByTestId('merchant-row-target');
		expect(targetRow.textContent).toContain('Target');
		expect(targetRow.textContent).toContain('$240.00');
		expect(targetRow.textContent).toContain('1 split');
		expect(targetRow.textContent).toContain('Receipt split');
		expect(targetRow.textContent).toContain('$120.00');

		// Single-category non-split merchant has no expand toggle
		expect(queryByTestId('merchant-expand-trader joes')).toBeNull();
		expect(queryByTestId('merchant-breakdown-target')).toBeNull();

		await fireEvent.click(getByTestId('merchant-expand-target'));
		const breakdown = getByTestId('merchant-breakdown-target');
		expect(breakdown.textContent).toContain('Groceries');
		expect(breakdown.textContent).toContain('$160.00');
		expect(breakdown.textContent).toContain('66.7%');
		expect(breakdown.textContent).toContain('Household');
		expect(breakdown.textContent).toContain('$80.00');
		expect(breakdown.textContent).toContain('33.3%');
		expect(breakdown.textContent).toContain('1 from receipt parsing');
	});

	it('shows top 10 merchants initially and expands to show all when toggled', async () => {
		const merchants = Array.from({ length: 12 }, (_, i) => makeMerchant(i + 1));
		const { getByTestId, queryByTestId } = render(TopMerchantsSection, {
			props: {
				merchantSpend: {
					totalMerchantCount: 12,
					totalSpend: 1122,
					splitPurchaseCount: 0,
					merchants
				}
			}
		});

		expect(getByTestId('merchant-row-merchant-1')).toBeTruthy();
		expect(getByTestId('merchant-row-merchant-10')).toBeTruthy();
		expect(queryByTestId('merchant-row-merchant-11')).toBeNull();

		await fireEvent.click(getByTestId('merchants-show-more-btn'));
		expect(getByTestId('merchant-row-merchant-11')).toBeTruthy();
		expect(getByTestId('merchant-row-merchant-12')).toBeTruthy();
	});

	it('renders empty state when there are no merchants', () => {
		const { getByTestId } = render(TopMerchantsSection, {
			props: {
				merchantSpend: {
					totalMerchantCount: 0,
					totalSpend: 0,
					splitPurchaseCount: 0,
					merchants: []
				}
			}
		});
		expect(getByTestId('top-merchants-empty')).toBeTruthy();
	});
});

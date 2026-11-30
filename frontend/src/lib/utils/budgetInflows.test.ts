import { describe, expect, it } from 'vitest';
import type { AccountItem, TransactionItemModel } from '$lib/types/transaction';
import { deriveAssignedInflows, sumAssignedInflows } from './budgetInflows';

function makeAccount(overrides: Partial<AccountItem> = {}): AccountItem {
	return {
		id: 'acct-checking',
		name: 'Regions Checking',
		type: 'checking',
		currentBalance: 5000,
		isOnBudget: true,
		cardMode: 'PAY_IN_FULL',
		aprPercentage: 0,
		externalAccountId: null,
		initialDebtBaseline: 0,
		statementDueDay: null,
		debtPayoffCategoryId: null,
		...overrides
	};
}

function makeTx(overrides: Partial<TransactionItemModel> = {}): TransactionItemModel {
	return {
		id: 'tx-1',
		accountId: 'acct-checking',
		origin: 'BANK_FEED',
		status: 'POSTED',
		amount: 100,
		merchantRaw: 'Deposit',
		categoryId: null,
		plannedIncomeId: null,
		transactionDate: '2026-11-27',
		isCleared: true,
		isTransfer: false,
		...overrides
	};
}

describe('budgetInflows', () => {
	const checking = makeAccount();
	const offBudget = makeAccount({
		id: 'acct-invest',
		name: 'Brokerage',
		type: 'investment',
		isOnBudget: false
	});
	const accountById = new Map<string, AccountItem>([
		[checking.id, checking],
		[offBudget.id, offBudget]
	]);

	it('excludes uncategorized positive transactions and category-assigned refunds', () => {
		const txs: TransactionItemModel[] = [
			makeTx({
				id: 'tx-assigned-beeline',
				merchantRaw: 'Beeline Payroll',
				amount: 7982.63,
				plannedIncomeId: 'inc-beeline'
			}),
			makeTx({
				id: 'tx-assigned-unplanned',
				merchantRaw: 'Transfer From Venmo',
				amount: 86.82,
				plannedIncomeId: 'inc-unplanned'
			}),
			makeTx({
				id: 'tx-uncategorized-payroll',
				merchantRaw: 'Iqnavigator Inc Payroll',
				amount: 3991.31,
				plannedIncomeId: null,
				categoryId: null
			}),
			makeTx({
				id: 'tx-refund',
				merchantRaw: 'Amazon Refund',
				amount: 45.0,
				plannedIncomeId: null,
				categoryId: 'cat-shopping'
			})
		];

		const items = deriveAssignedInflows(txs, accountById);
		expect(items.map((i) => i.id)).toEqual(['tx-assigned-beeline', 'tx-assigned-unplanned']);
		expect(sumAssignedInflows(items)).toBeCloseTo(8069.45, 2);
	});

	it('excludes transfers and off-budget accounts even if plannedIncomeId is set', () => {
		const txs: TransactionItemModel[] = [
			makeTx({
				id: 'tx-transfer',
				amount: 500,
				isTransfer: true,
				plannedIncomeId: 'inc-beeline'
			}),
			makeTx({
				id: 'tx-off-budget',
				accountId: offBudget.id,
				amount: 1000,
				plannedIncomeId: 'inc-beeline'
			})
		];

		const items = deriveAssignedInflows(txs, accountById);
		expect(items).toEqual([]);
		expect(sumAssignedInflows(items)).toBe(0);
	});

	it('counts only splits with plannedIncomeId on split transactions', () => {
		const txs: TransactionItemModel[] = [
			makeTx({
				id: 'tx-split',
				amount: 1500,
				plannedIncomeId: null,
				splits: [
					{ id: 's-1', amount: 1000, categoryId: null, plannedIncomeId: 'inc-beeline', userNotes: null },
					{ id: 's-2', amount: 300, categoryId: 'cat-reimburse', plannedIncomeId: null, userNotes: null },
					{ id: 's-3', amount: 200, categoryId: null, plannedIncomeId: null, userNotes: null }
				]
			})
		];

		const items = deriveAssignedInflows(txs, accountById);
		expect(items).toHaveLength(1);
		expect(items[0]).toMatchObject({
			id: 'tx-split:s-1',
			transactionId: 'tx-split',
			plannedIncomeId: 'inc-beeline',
			amount: 1000
		});
		expect(sumAssignedInflows(items)).toBe(1000);
	});
});

import type { InlineActivityItem } from '$lib/types/budget';
import type { AccountItem, TransactionItemModel } from '$lib/types/transaction';

/**
 * Extracts budget inflow items from transactions that are explicitly assigned to a
 * planned income source (either at the transaction level or on individual splits).
 * Uncategorized/unassigned positive transactions, category-assigned refunds, transfers,
 * and off-budget account transactions are excluded so uncategorized income is never
 * counted in the budget.
 */
export function deriveAssignedInflows(
	transactions: TransactionItemModel[],
	accountById: Map<string, AccountItem>
): InlineActivityItem[] {
	const items: InlineActivityItem[] = [];

	for (const tx of transactions) {
		if (tx.isTransfer) continue;
		const acct = accountById.get(tx.accountId);
		if (acct && !acct.isOnBudget) continue;
		const merchant = tx.merchantClean?.trim() || tx.merchantRaw;
		const accountName = tx.accountName || acct?.name || 'Account';

		if (tx.splits && tx.splits.length > 0) {
			for (const split of tx.splits) {
				if (!split.plannedIncomeId) continue;
				items.push({
					id: `${tx.id}:${split.id}`,
					transactionId: tx.id,
					plannedIncomeId: split.plannedIncomeId,
					date: tx.transactionDate,
					merchant,
					accountName,
					amount: split.amount,
					status: tx.status,
					pendingDropped: tx.pendingDropped
				});
			}
		} else if (tx.plannedIncomeId) {
			items.push({
				id: tx.id,
				transactionId: tx.id,
				plannedIncomeId: tx.plannedIncomeId,
				date: tx.transactionDate,
				merchant,
				accountName,
				amount: tx.amount,
				status: tx.status,
				pendingDropped: tx.pendingDropped
			});
		}
	}

	return items;
}

export function sumAssignedInflows(inflowTransactions: InlineActivityItem[]): number {
	return inflowTransactions.reduce((sum, tx) => sum + tx.amount, 0);
}

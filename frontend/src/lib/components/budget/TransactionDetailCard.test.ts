import { fireEvent, render, waitFor } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import TransactionDetailCard from './TransactionDetailCard.svelte';
import type { CategoryBudget } from '$lib/types/budget';
import type { AccountItem, TransactionItemModel } from '$lib/types/transaction';

const account: AccountItem = {
	id: 'acct-1',
	name: 'CHRISCHECKING (1602)',
	type: 'checking',
	currentBalance: 2891.1,
	isOnBudget: true,
	cardMode: 'PAY_IN_FULL',
	aprPercentage: 0,
	externalAccountId: 'ext-1',
	initialDebtBaseline: 0,
	statementDueDay: null,
	debtPayoffCategoryId: null
};

const categories: CategoryBudget[] = [
	{
		id: 'cat-1',
		name: 'Groceries',
		groupName: 'Essentials',
		rolloverMode: 'SWEEP',
		sweepTargetCategoryId: null,
		targetAmount: null,
		targetDate: null,
		targetCadence: 'NONE',
		sortOrder: 0,
		originalPlanned: 500,
		effectiveTarget: 500,
		spentCleared: 50,
		spentPending: 0,
		remaining: 450
	},
	{
		id: 'cat-2',
		name: 'Household',
		groupName: 'Home',
		rolloverMode: 'SWEEP',
		sweepTargetCategoryId: null,
		targetAmount: null,
		targetDate: null,
		targetCadence: 'NONE',
		sortOrder: 1,
		originalPlanned: 200,
		effectiveTarget: 200,
		spentCleared: 0,
		spentPending: 0,
		remaining: 200
	}
];

const transaction: TransactionItemModel = {
	id: 'tx-100',
	accountId: 'acct-1',
	origin: 'BANK_FEED',
	status: 'POSTED',
	amount: -45.67,
	merchantRaw: 'TRADER JOES #123 SEATTLE WA',
	merchantClean: "Trader Joe's",
	categoryId: 'cat-1',
	transactionDate: '2026-11-20',
	userNotes: 'Weekly groceries',
	isCleared: true,
	isTransfer: false
};

const debtCard: AccountItem = {
	id: 'acct-card',
	name: 'Mastercard (9921)',
	type: 'credit_card',
	currentBalance: -1681.69,
	isOnBudget: true,
	cardMode: 'DEBT_PAYDOWN',
	aprPercentage: 24.99,
	externalAccountId: 'ext-card',
	initialDebtBaseline: 2000,
	statementDueDay: 15,
	debtPayoffCategoryId: 'cat-debt'
};

const debtCategory: CategoryBudget = {
	id: 'cat-debt',
	name: 'Credit Card Debt',
	groupName: 'Debt',
	rolloverMode: 'SWEEP',
	sweepTargetCategoryId: null,
	targetAmount: null,
	targetDate: null,
	targetCadence: 'NONE',
	sortOrder: 2,
	originalPlanned: 300,
	effectiveTarget: 300,
	spentCleared: 0,
	spentPending: 0,
	remaining: 300
};

// A positive credit (statement credit / points redemption) on the DEBT_PAYDOWN card.
const creditTx: TransactionItemModel = {
	id: 'tx-credit',
	accountId: 'acct-card',
	origin: 'BANK_FEED',
	status: 'POSTED',
	amount: 58.13,
	merchantRaw: 'POINTS REDEMPTION',
	merchantClean: 'Points Redemption',
	categoryId: null,
	transactionDate: '2026-12-01',
	userNotes: null,
	isCleared: true,
	isTransfer: false
};

describe('TransactionDetailCard', () => {
	it('renders full transaction details and saves edited merchant, category, and notes', async () => {
		const onUpdateTransaction = vi.fn().mockResolvedValue(undefined);
		const onClose = vi.fn();

		const { getByText, getByLabelText, getByRole, getByTestId } = render(TransactionDetailCard, {
			props: {
				transaction,
				account,
				categories,
				variant: 'panel',
				onClose,
				onUpdateTransaction
			}
		});

		expect(getByText("Trader Joe's")).toBeTruthy();
		expect(getByText(/Original: TRADER JOES #123 SEATTLE WA/)).toBeTruthy();
		expect(getByText('-$45.67')).toBeTruthy();
		expect(getByText('Nov 20, 2026')).toBeTruthy();
		expect(getByText('CHRISCHECKING (1602)')).toBeTruthy();
		expect(getByText('Bank Sync')).toBeTruthy();

		// Search filters category pills
		await fireEvent.input(getByLabelText('Search categories'), { target: { value: 'House' } });
		expect(getByTestId('tx-detail-category-picker').textContent).toContain('Household');
		expect(getByTestId('tx-detail-category-picker').textContent).not.toContain('Groceries');
		await fireEvent.input(getByLabelText('Search categories'), { target: { value: '' } });

		await fireEvent.input(getByLabelText('Merchant'), { target: { value: 'Trader Joes Market' } });
		await fireEvent.input(getByLabelText('Notes'), { target: { value: 'Snacks' } });
		await fireEvent.click(getByTestId('tx-detail-category-clear'));

		// Clicking Uncategorized saves the dirty edits in the same PATCH and closes the panel.
		await waitFor(() => {
			expect(onUpdateTransaction).toHaveBeenCalledWith('tx-100', {
				merchantClean: 'Trader Joes Market',
				userNotes: 'Snacks',
				clearCategory: true,
				clearPlannedIncome: true
			});
			expect(onClose).toHaveBeenCalledTimes(1);
		});
	});

	it('saves edited merchant and notes through Save Changes without a category click', async () => {
		const onUpdateTransaction = vi.fn().mockResolvedValue(undefined);

		const { getByLabelText, getByRole } = render(TransactionDetailCard, {
			props: {
				transaction,
				account,
				categories,
				variant: 'panel',
				onClose: vi.fn(),
				onUpdateTransaction
			}
		});

		await fireEvent.input(getByLabelText('Merchant'), { target: { value: 'Trader Joes Market' } });
		await fireEvent.input(getByLabelText('Notes'), { target: { value: 'Snacks' } });
		await fireEvent.click(getByRole('button', { name: 'Save Changes' }));

		await waitFor(() => {
			expect(onUpdateTransaction).toHaveBeenCalledWith('tx-100', {
				merchantClean: 'Trader Joes Market',
				userNotes: 'Snacks',
				categoryId: 'cat-1',
				clearPlannedIncome: true
			});
		});
	});

	it('saves and auto-closes when a category pill is clicked in the desktop panel', async () => {
		const onUpdateTransaction = vi.fn().mockResolvedValue(undefined);
		const onClose = vi.fn();
		const { getAllByTestId } = render(TransactionDetailCard, {
			props: {
				transaction,
				account,
				categories,
				variant: 'panel',
				onClose,
				onUpdateTransaction
			}
		});

		await fireEvent.click(getAllByTestId('tx-detail-category-option')[1]!);

		await waitFor(() => {
			expect(onUpdateTransaction).toHaveBeenCalledWith('tx-100', {
				categoryId: 'cat-2',
				clearPlannedIncome: true
			});
			expect(onClose).toHaveBeenCalledTimes(1);
		});
	});

	it('saves and auto-closes when a category pill is clicked in the mobile dialog', async () => {
		const onUpdateTransaction = vi.fn().mockResolvedValue(undefined);
		const onClose = vi.fn();
		const { getAllByTestId } = render(TransactionDetailCard, {
			props: {
				transaction,
				account,
				categories,
				variant: 'modal',
				onClose,
				onUpdateTransaction
			}
		});

		await fireEvent.click(getAllByTestId('tx-detail-category-option')[1]!);

		await waitFor(() => {
			expect(onUpdateTransaction).toHaveBeenCalledWith('tx-100', {
				categoryId: 'cat-2',
				clearPlannedIncome: true
			});
			expect(onClose).toHaveBeenCalledTimes(1);
		});
	});

	it('preserves dirty budget month and notes edits in the category auto-save payload', async () => {
		const onUpdateTransaction = vi.fn().mockResolvedValue(undefined);
		const onClose = vi.fn();

		const { getByTestId, getByLabelText, getAllByTestId } = render(TransactionDetailCard, {
			props: {
				transaction,
				account,
				categories,
				onClose,
				onUpdateTransaction
			}
		});

		await fireEvent.input(getByLabelText('Merchant'), { target: { value: 'Trader Joes Market' } });
		await fireEvent.input(getByLabelText('Notes'), { target: { value: 'Snacks' } });
		await fireEvent.input(getByTestId('tx-detail-budget-month') as HTMLInputElement, {
			target: { value: '2026-10' }
		});
		await fireEvent.click(getAllByTestId('tx-detail-category-option')[1]!);

		await waitFor(() => {
			expect(onUpdateTransaction).toHaveBeenCalledWith('tx-100', {
				merchantClean: 'Trader Joes Market',
				userNotes: 'Snacks',
				budgetMonth: '2026-10',
				categoryId: 'cat-2',
				clearPlannedIncome: true
			});
			expect(onClose).toHaveBeenCalledTimes(1);
		});
	});

	it('omits unchanged fields from the category auto-save payload', async () => {
		const onUpdateTransaction = vi.fn().mockResolvedValue(undefined);

		const { getAllByTestId } = render(TransactionDetailCard, {
			props: {
				// A fresh bank-synced row has no merchantClean and no notes to resend.
				transaction: { ...transaction, merchantClean: null, userNotes: null, categoryId: null },
				account,
				categories,
				onClose: vi.fn(),
				onUpdateTransaction
			}
		});

		await fireEvent.click(getAllByTestId('tx-detail-category-option')[0]!);

		await waitFor(() => {
			expect(onUpdateTransaction).toHaveBeenCalledWith('tx-100', {
				categoryId: 'cat-1',
				clearPlannedIncome: true
			});
		});
	});

	it('saves and auto-closes when an income pill is clicked', async () => {
		const onUpdateTransaction = vi.fn().mockResolvedValue(undefined);
		const onClose = vi.fn();

		const { getByTestId, getByText } = render(TransactionDetailCard, {
			props: {
				transaction: { ...transaction, categoryId: null },
				account,
				categories,
				incomes: [
					{
						id: 'inc-1',
						workspaceId: 'ws-1',
						yearMonth: '2026-11',
						name: 'Paycheck',
						amount: 3200,
						createdAt: '2026-11-01T00:00:00Z'
					}
				],
				onClose,
				onUpdateTransaction
			}
		});

		await fireEvent.click(getByText('Show income options'));
		await fireEvent.click(getByTestId('tx-detail-income-option'));

		await waitFor(() => {
			expect(onUpdateTransaction).toHaveBeenCalledWith('tx-100', {
				plannedIncomeId: 'inc-1',
				clearCategory: true
			});
			expect(onClose).toHaveBeenCalledTimes(1);
		});
	});

	it('keeps the panel open with an error when the category auto-save fails', async () => {
		const onUpdateTransaction = vi.fn().mockRejectedValue(new Error('month is closed'));
		const onClose = vi.fn();

		const { getAllByTestId, getByRole } = render(TransactionDetailCard, {
			props: {
				transaction,
				account,
				categories,
				onClose,
				onUpdateTransaction
			}
		});

		await fireEvent.click(getAllByTestId('tx-detail-category-option')[1]!);

		await waitFor(() => expect(getByRole('alert').textContent).toContain('month is closed'));
		expect(onClose).not.toHaveBeenCalled();
	});

	it('blocks the category auto-save when the merchant is blank', async () => {
		const onUpdateTransaction = vi.fn().mockResolvedValue(undefined);
		const onClose = vi.fn();

		const { getByLabelText, getAllByTestId, getByRole } = render(TransactionDetailCard, {
			props: {
				transaction,
				account,
				categories,
				onClose,
				onUpdateTransaction
			}
		});

		await fireEvent.input(getByLabelText('Merchant'), { target: { value: '   ' } });
		await fireEvent.click(getAllByTestId('tx-detail-category-option')[1]!);

		await waitFor(() =>
			expect(getByRole('alert').textContent).toContain('Merchant name is required')
		);
		expect(onUpdateTransaction).not.toHaveBeenCalled();
		expect(onClose).not.toHaveBeenCalled();
	});

	it('saves and auto-closes on a category click for an offline queued transaction', async () => {
		const onUpdateTransaction = vi.fn().mockResolvedValue(undefined);
		const onClose = vi.fn();

		const { getAllByTestId } = render(TransactionDetailCard, {
			props: {
				transaction: {
					...transaction,
					id: 'offline-456',
					origin: 'MANUAL_OFFLINE',
					status: 'PENDING',
					merchantClean: null,
					categoryId: null
				},
				account,
				categories,
				onClose,
				onUpdateTransaction
			}
		});

		await fireEvent.click(getAllByTestId('tx-detail-category-option')[1]!);

		await waitFor(() => {
			expect(onUpdateTransaction).toHaveBeenCalledWith('offline-456', {
				categoryId: 'cat-2',
				clearPlannedIncome: true
			});
			expect(onClose).toHaveBeenCalledTimes(1);
		});
	});

	it('requires confirmation before deleting and closes after delete', async () => {
		const onDeleteTransaction = vi.fn().mockResolvedValue(undefined);
		const onClose = vi.fn();

		const { getByTestId } = render(TransactionDetailCard, {
			props: {
				transaction,
				account,
				categories,
				variant: 'modal',
				onClose,
				onDeleteTransaction
			}
		});

		await fireEvent.click(getByTestId('tx-detail-delete-btn'));
		expect(onDeleteTransaction).not.toHaveBeenCalled();

		await fireEvent.click(getByTestId('tx-detail-confirm-delete'));
		await waitFor(() => {
			expect(onDeleteTransaction).toHaveBeenCalledWith('tx-100');
			expect(onClose).toHaveBeenCalledTimes(1);
		});
	});

	it('splits a transaction across multiple categories and supports unsplitting', async () => {
		const onReplaceSplits = vi.fn().mockResolvedValue(undefined);

		const { getByTestId, getByLabelText } = render(TransactionDetailCard, {
			props: {
				transaction,
				account,
				categories,
				variant: 'panel',
				onClose: vi.fn(),
				onReplaceSplits
			}
		});

		await fireEvent.click(getByTestId('tx-detail-split-btn'));
		expect(getByTestId('tx-split-editor')).toBeTruthy();

		await fireEvent.click(getByLabelText('Split 1 category'));
		await fireEvent.click(getByTestId('split-0-cat-list').querySelectorAll('button')[0]!);
		await fireEvent.input(getByLabelText('Split 1 amount'), { target: { value: '30.00' } });
		await fireEvent.click(getByLabelText('Split 2 category'));
		await fireEvent.click(getByTestId('split-1-cat-list').querySelectorAll('button')[1]!);
		await fireEvent.click(getByTestId('split-fill-remaining-1'));
		await fireEvent.input(getByLabelText('Split 2 note'), { target: { value: 'Soap' } });

		await fireEvent.click(getByTestId('split-save-btn'));
		await waitFor(() => {
			expect(onReplaceSplits).toHaveBeenCalledWith('tx-100', {
				splits: [
					{ amount: -30, categoryId: 'cat-1', userNotes: '' },
					{ amount: -15.67, categoryId: 'cat-2', userNotes: 'Soap' }
				]
			});
		});

		// Re-render as an already split transaction and test Unsplit
		const splitTx: TransactionItemModel = {
			...transaction,
			categoryId: null,
			splits: [
				{ id: 's-1', amount: -30, categoryId: 'cat-1', userNotes: null },
				{ id: 's-2', amount: -15.67, categoryId: 'cat-2', userNotes: 'Soap' }
			]
		};
		const unsplitView = render(TransactionDetailCard, {
			props: {
				transaction: splitTx,
				account,
				categories,
				initialSplitMode: true,
				onClose: vi.fn(),
				onReplaceSplits
			}
		});

		await fireEvent.click(unsplitView.getByTestId('split-unsplit-btn'));
		await waitFor(() => {
			expect(onReplaceSplits).toHaveBeenLastCalledWith('tx-100', {
				splits: [],
				categoryId: 'cat-1',
				plannedIncomeId: null
			});
		});
	});

	it('renders rule attribution, Approve button, suggestions, and Create Rule button', async () => {
		const onApproveReview = vi.fn().mockResolvedValue(undefined);
		const onUpdateTransaction = vi.fn().mockResolvedValue(undefined);
		const onCreateRule = vi.fn();
		const onClose = vi.fn();

		const { getByTestId } = render(TransactionDetailCard, {
			props: {
				transaction: {
					...transaction,
					categorizedBy: 'RULE',
					needsReview: true
				},
				account,
				categories,
				suggestions: [
					{
						targetType: 'CATEGORY',
						categoryId: 'cat-2',
						name: 'Household',
						score: 0.92,
						reason: 'Similar amount'
					}
				],
				onClose,
				onApproveReview,
				onUpdateTransaction,
				onCreateRule
			}
		});

		expect(getByTestId('tx-detail-auto-badge').textContent).toContain('Auto-categorized by rule');
		await fireEvent.click(getByTestId('tx-detail-approve-btn'));
		await waitFor(() => expect(onApproveReview).toHaveBeenCalledWith('tx-100'));

		await fireEvent.click(getByTestId('tx-detail-create-rule-btn'));
		expect(onCreateRule).toHaveBeenCalledTimes(1);

		expect(getByTestId('tx-detail-suggestion-chip').textContent).toContain('Household');
		expect(getByTestId('tx-detail-suggestion-chip').textContent).toContain('Similar amount');
		await fireEvent.click(getByTestId('tx-detail-suggestion-chip'));
		await waitFor(() => {
			expect(onUpdateTransaction).toHaveBeenCalledWith('tx-100', {
				categoryId: 'cat-2',
				clearPlannedIncome: true
			});
			expect(onClose).toHaveBeenCalledTimes(1);
		});
	});

	it('pins Uncategorized at the top of the picker and clears with a single click', async () => {
		const onUpdateTransaction = vi.fn().mockResolvedValue(undefined);
		const onClose = vi.fn();

		const { getByTestId } = render(TransactionDetailCard, {
			props: {
				transaction,
				account,
				categories,
				onClose,
				onUpdateTransaction
			}
		});

		const picker = getByTestId('tx-detail-category-picker');
		const firstButton = picker.querySelector('button');
		expect(firstButton?.getAttribute('data-testid')).toBe('tx-detail-category-clear');

		await fireEvent.click(getByTestId('tx-detail-category-header-clear'));

		await waitFor(() => {
			expect(onUpdateTransaction).toHaveBeenCalledWith('tx-100', {
				clearCategory: true,
				clearPlannedIncome: true
			});
			expect(onClose).toHaveBeenCalledTimes(1);
		});
	});

	it('allows changing budget month with a date mismatch warning and ignoring from review', async () => {
		const onUpdateTransaction = vi.fn().mockResolvedValue(undefined);

		const { getByTestId, getByText } = render(TransactionDetailCard, {
			props: {
				transaction: {
					...transaction,
					categoryId: null,
					transactionDate: '2026-10-30'
				},
				account,
				categories,
				onClose: vi.fn(),
				onUpdateTransaction
			}
		});

		const monthInput = getByTestId('tx-detail-budget-month') as HTMLInputElement;
		await fireEvent.input(monthInput, { target: { value: '2026-11' } });
		expect(getByTestId('tx-detail-budget-month-warning').textContent).toContain('Date mismatch');

		await fireEvent.click(getByText('Save Changes'));
		await waitFor(() =>
			expect(onUpdateTransaction).toHaveBeenCalledWith('tx-100', {
				merchantClean: "Trader Joe's",
				userNotes: 'Weekly groceries',
				budgetMonth: '2026-11',
				clearCategory: true,
				clearPlannedIncome: true
			})
		);

		await fireEvent.click(getByTestId('tx-detail-ignore-review-btn'));
		await waitFor(() =>
			expect(onUpdateTransaction).toHaveBeenCalledWith('tx-100', { reviewIgnored: true })
		);
	});

	it('allows editing and deleting failed offline queued transactions and displays sync error', async () => {
		const onUpdateTransaction = vi.fn().mockResolvedValue(undefined);
		const onDeleteTransaction = vi.fn().mockResolvedValue(undefined);
		const onClose = vi.fn();

		const { getByTestId, getByLabelText, getByText } = render(TransactionDetailCard, {
			props: {
				transaction: {
					...transaction,
					id: 'offline-123',
					origin: 'MANUAL_OFFLINE',
					status: 'PENDING',
					merchantClean: null,
					syncStatus: 'FAILED',
					lastError: 'unknown_account'
				},
				account,
				categories,
				onClose,
				onUpdateTransaction,
				onDeleteTransaction
			}
		});

		expect(getByTestId('tx-detail-sync-error').textContent).toContain('unknown_account');

		await fireEvent.input(getByLabelText('Merchant'), { target: { value: 'Local Market' } });
		await fireEvent.click(getByText('Save Changes'));
		await waitFor(() =>
			expect(onUpdateTransaction).toHaveBeenCalledWith('offline-123', {
				merchantClean: 'Local Market',
				userNotes: 'Weekly groceries',
				categoryId: 'cat-1',
				clearPlannedIncome: true
			})
		);

		await fireEvent.click(getByTestId('tx-detail-delete-btn'));
		await fireEvent.click(getByTestId('tx-detail-confirm-delete'));
		await waitFor(() => {
			expect(onDeleteTransaction).toHaveBeenCalledWith('offline-123');
			expect(onClose).toHaveBeenCalledTimes(1);
		});
	});

	it('renders Dropped by bank callout, merge picker, and executes merge', async () => {
		const onMergePending = vi.fn().mockResolvedValue(undefined);
		const loadMergeCandidates = vi.fn().mockResolvedValue([
			{
				id: 'tx-posted-1',
				accountId: 'acct-1',
				origin: 'BANK_FEED',
				status: 'POSTED',
				amount: -15,
				merchantRaw: 'PWP PRIVACY',
				merchantClean: 'Pwp Privacy',
				categoryId: null,
				transactionDate: '2026-11-27',
				isCleared: true
			}
		]);

		const { getByTestId, getByText } = render(TransactionDetailCard, {
			props: {
				transaction: {
					...transaction,
					id: 'tx-pending-1',
					status: 'PENDING',
					isCleared: false,
					pendingDropped: true,
					merchantRaw: 'PWP*PRIVACY 202 11242229 8261',
					merchantClean: 'Pwp*privacy 202',
					amount: -15
				},
				account,
				categories,
				onClose: vi.fn(),
				onMergePending,
				loadMergeCandidates
			}
		});

		expect(getByTestId('tx-detail-dropped-badge').textContent).toContain('Dropped by bank');
		expect(getByTestId('tx-detail-pending-merge-section').textContent).toContain('no longer reports this pending authorization');

		await fireEvent.click(getByTestId('tx-detail-open-merge-btn'));
		await waitFor(() => {
			expect(loadMergeCandidates).toHaveBeenCalledWith('tx-pending-1');
			expect(getByText('Pwp Privacy')).toBeTruthy();
			expect(getByText('Exact amount')).toBeTruthy();
		});

		await fireEvent.click(getByTestId('tx-detail-merge-candidate-btn'));
		await waitFor(() => {
			expect(onMergePending).toHaveBeenCalledWith('tx-pending-1', 'tx-posted-1');
		});
	});

	it('allows resolving dropped pending transactions in a closed month when permitted', async () => {
		const onDeleteTransaction = vi.fn().mockResolvedValue(undefined);
		const onMergePending = vi.fn().mockResolvedValue(undefined);
		const loadMergeCandidates = vi.fn().mockResolvedValue([]);

		const { getByTestId } = render(TransactionDetailCard, {
			props: {
				transaction: {
					...transaction,
					id: 'tx-closed-dropped',
					status: 'PENDING',
					isCleared: false,
					pendingDropped: true
				},
				account,
				categories,
				readOnly: true,
				canResolveDroppedInClosedMonth: true,
				onClose: vi.fn(),
				onDeleteTransaction,
				onMergePending,
				loadMergeCandidates
			}
		});

		expect(getByTestId('tx-detail-pending-merge-section').textContent).toContain('This month is closed');
		expect(getByTestId('tx-detail-open-merge-btn')).toBeTruthy();

		await fireEvent.click(getByTestId('tx-detail-delete-btn'));
		await fireEvent.click(getByTestId('tx-detail-confirm-delete'));
		await waitFor(() => {
			expect(onDeleteTransaction).toHaveBeenCalledWith('tx-closed-dropped');
		});
	});

	it('hides Approve button when needsReview is true on an uncategorized transaction', () => {
		const { queryByTestId } = render(TransactionDetailCard, {
			props: {
				transaction: {
					...transaction,
					id: 'tx-uncat-review',
					categoryId: null,
					plannedIncomeId: null,
					needsReview: true
				},
				account,
				categories,
				onClose: vi.fn(),
				onApproveReview: vi.fn().mockResolvedValue(undefined)
			}
		});

		expect(queryByTestId('tx-detail-approve-btn')).toBeNull();
	});

	it('lazily loads and displays linked receipt details and falls back gracefully on error', async () => {
		const loadReceipt = vi.fn().mockResolvedValue({
			id: 'rcpt-1',
			workspace_id: 'ws-1',
			sender_email: 'auto-confirm@amazon.com',
			subject: 'Your Amazon.com order #111-2222222-3333333',
			order_id: '111-2222222-3333333',
			merchant_name: 'Amazon',
			total_amount: '42.50',
			receipt_date: '2026-11-18',
			status: 'MATCHED_SINGLE',
			source: 'EMAIL',
			splits_applied: false,
			line_items: [
				{
					id: 'li-1',
					description: 'Sparkling Water 12-Pack',
					amount: '12.50',
					quantity: 2,
					sort_order: 0
				},
				{
					id: 'li-2',
					description: 'Dish Soap',
					amount: '17.50',
					quantity: 1,
					sort_order: 1
				}
			],
			attachments: [],
			linked_transaction_ids: ['tx-rcpt'],
			created_at: '2026-11-18T12:00:00Z',
			updated_at: '2026-11-18T12:00:00Z'
		});

		const { getByTestId, getByText } = render(TransactionDetailCard, {
			props: {
				transaction: {
					...transaction,
					id: 'tx-rcpt',
					linkedReceiptIds: ['rcpt-1']
				},
				account,
				categories,
				onClose: vi.fn(),
				loadReceipt
			}
		});

		await waitFor(() => {
			expect(loadReceipt).toHaveBeenCalledWith('rcpt-1');
			expect(getByTestId('tx-detail-linked-receipts')).toBeTruthy();
			expect(getByText('Your Amazon.com order #111-2222222-3333333')).toBeTruthy();
			expect(getByText('Order #111-2222222-3333333')).toBeTruthy();
			expect(getByText(/Sparkling Water 12-Pack/)).toBeTruthy();
			expect(getByText('×2')).toBeTruthy();
			expect(getByTestId('tx-detail-receipt-link').getAttribute('href')).toBe('/receipts?highlight=rcpt-1');
		});
	});

	it('falls back gracefully when loading linked receipt fails', async () => {
		const failingLoad = vi.fn().mockRejectedValue(new Error('Network error'));
		const { getByTestId, getByText } = render(TransactionDetailCard, {
			props: {
				transaction: {
					...transaction,
					id: 'tx-rcpt-err',
					linkedReceiptIds: ['rcpt-err']
				},
				account,
				categories,
				onClose: vi.fn(),
				loadReceipt: failingLoad
			}
		});

		await waitFor(() => {
			expect(getByText('Network error')).toBeTruthy();
			expect(getByTestId('tx-detail-receipt-link').getAttribute('href')).toBe(
				'/receipts?highlight=rcpt-err'
			);
		});
	});

	it('offers Apply as debt reduction for a positive credit on a DEBT_PAYDOWN card', async () => {
		const onUpdateTransaction = vi.fn().mockResolvedValue(undefined);
		const { getByTestId } = render(TransactionDetailCard, {
			props: {
				transaction: creditTx,
				account: debtCard,
				categories: [...categories, debtCategory],
				variant: 'panel',
				onClose: vi.fn(),
				onUpdateTransaction
			}
		});

		await fireEvent.click(getByTestId('tx-detail-apply-debt-reduction-btn'));
		await waitFor(() => {
			expect(onUpdateTransaction).toHaveBeenCalledWith('tx-credit', {
				isDebtCreditExcluded: true
			});
		});
	});

	it('shows a debt credit badge and Undo for an already-excluded credit', async () => {
		const onUpdateTransaction = vi.fn().mockResolvedValue(undefined);
		const { getByTestId } = render(TransactionDetailCard, {
			props: {
				transaction: { ...creditTx, isDebtCreditExcluded: true },
				account: debtCard,
				categories: [...categories, debtCategory],
				onClose: vi.fn(),
				onUpdateTransaction
			}
		});

		expect(getByTestId('tx-detail-debt-credit-badge').textContent).toContain(
			'Debt credit (balance only)'
		);
		// The apply button is hidden once already excluded.
		expect(getByTestId('tx-detail-undo-debt-reduction-btn')).toBeTruthy();

		await fireEvent.click(getByTestId('tx-detail-undo-debt-reduction-btn'));
		await waitFor(() => {
			expect(onUpdateTransaction).toHaveBeenCalledWith('tx-credit', {
				isDebtCreditExcluded: false
			});
		});
	});

	it('does not offer debt reduction for a debit or a non-DEBT_PAYDOWN card', () => {
		const { queryByTestId } = render(TransactionDetailCard, {
			props: {
				transaction, // negative amount on a checking account
				account,
				categories,
				onClose: vi.fn(),
				onUpdateTransaction: vi.fn().mockResolvedValue(undefined)
			}
		});
		expect(queryByTestId('tx-detail-apply-debt-reduction-btn')).toBeNull();
		expect(queryByTestId('tx-detail-debt-credit-badge')).toBeNull();
	});

	it('warns instead of auto-saving when a card credit is assigned its own debt-payoff category', async () => {
		const onUpdateTransaction = vi.fn().mockResolvedValue(undefined);
		const onClose = vi.fn();
		const { getByTestId, getByText, queryByTestId } = render(TransactionDetailCard, {
			props: {
				transaction: creditTx,
				account: debtCard,
				categories: [...categories, debtCategory],
				onClose,
				onUpdateTransaction
			}
		});

		expect(queryByTestId('tx-detail-debt-category-hint')).toBeNull();
		await fireEvent.click(getByText('Credit Card Debt'));
		await waitFor(() => {
			expect(getByTestId('tx-detail-debt-category-hint').textContent).toContain(
				'Apply as debt reduction'
			);
		});
		expect(onUpdateTransaction).not.toHaveBeenCalled();
		expect(onClose).not.toHaveBeenCalled();
	});
});

import { fireEvent, render, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { ReceiptDTO } from '$lib/api/receipts';

const {
	gotoMock,
	authState,
	workspaceState,
	demoState,
	navBadgesState,
	fetchReceiptsMock,
	updateReceiptMock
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
	navBadgesState: {
		unreviewedReceiptsCount: 0
	},
	fetchReceiptsMock: vi.fn(),
	updateReceiptMock: vi.fn()
}));

vi.mock('$app/navigation', () => ({ goto: gotoMock }));
vi.mock('$app/state', () => ({
	page: {
		url: new URL('http://localhost/receipts')
	}
}));
vi.mock('$lib/stores/auth.svelte', () => ({ auth: authState }));
vi.mock('$lib/stores/workspace.svelte', () => ({ workspace: workspaceState }));
vi.mock('$lib/stores/demo.svelte', () => ({ demo: demoState }));
vi.mock('$lib/stores/navBadges.svelte', () => ({ navBadges: navBadgesState }));
vi.mock('$lib/api/budget', () => ({
	fetchMonthBudget: vi.fn().mockResolvedValue({ categories: [] })
}));
vi.mock('$lib/api/transactions', () => ({
	fetchAccounts: vi.fn().mockResolvedValue([]),
	fetchAllTransactions: vi.fn().mockResolvedValue({ items: [], total: 0 })
}));
vi.mock('$lib/api/receipts', async () => {
	const actual = await vi.importActual<typeof import('$lib/api/receipts')>('$lib/api/receipts');
	return {
		...actual,
		fetchReceipts: (...args: unknown[]) => fetchReceiptsMock(...args),
		updateReceipt: (...args: unknown[]) => updateReceiptMock(...args)
	};
});

import ReceiptsPage from './+page.svelte';

function makeReceipt(overrides: Partial<ReceiptDTO> = {}): ReceiptDTO {
	return {
		id: 'rcpt-edit-1',
		workspace_id: 'ws-1',
		sender_email: '',
		order_id: 'ORD-100',
		merchant_name: 'Target',
		total_amount: '50.00',
		tax_amount: '4.00',
		shipping_amount: '0.00',
		discount_amount: '0.00',
		receipt_date: '2026-12-17',
		status: 'ORPHANED',
		source: 'UPLOAD',
		splits_applied: false,
		line_items: [
			{
				id: 'li-1',
				description: 'Coffee',
				amount: '12.50',
				quantity: 1,
				sort_order: 0,
				suggested_category_id: null
			}
		],
		attachments: [],
		linked_transaction_ids: [],
		created_at: '2026-12-18T00:00:00Z',
		updated_at: '2026-12-18T00:00:00Z',
		...overrides
	};
}

describe('ReceiptsPage Edit Receipt modal', () => {
	beforeEach(() => {
		vi.clearAllMocks();
		HTMLDialogElement.prototype.showModal = function (this: HTMLDialogElement) {
			this.setAttribute('open', '');
		};
		HTMLDialogElement.prototype.close = function (this: HTMLDialogElement) {
			this.removeAttribute('open');
		};
	});

	it('updates receipt with numeric total, tax, shipping, discount, and line item amounts as strings', async () => {
		const initial = makeReceipt();
		const updated = makeReceipt({
			total_amount: '95.7',
			tax_amount: '7.5',
			shipping_amount: '5',
			discount_amount: '2.5'
		});
		fetchReceiptsMock.mockResolvedValueOnce({ items: [initial], total: 1, counts: {} });
		updateReceiptMock.mockResolvedValueOnce(updated);

		const { container, getByLabelText, getByRole } = render(ReceiptsPage);

		await waitFor(() => expect(getByRole('button', { name: 'Edit' })).toBeTruthy());
		await fireEvent.click(getByRole('button', { name: 'Edit' }));

		await fireEvent.input(getByLabelText('Total ($)'), { target: { value: '95.70' } });
		await fireEvent.input(getByLabelText('Tax ($)'), { target: { value: '7.50' } });
		await fireEvent.input(getByLabelText('Shipping ($)'), { target: { value: '5' } });
		await fireEvent.input(getByLabelText('Discount ($)'), { target: { value: '2.50' } });

		const editDialog = container.querySelector('dialog[aria-labelledby="edit-receipt-modal-title"]')!;
		const lineItemAmount = editDialog.querySelector(
			'input[type="number"][placeholder="0.00"]'
		) as HTMLInputElement;
		await fireEvent.input(lineItemAmount, { target: { value: '15.25' } });

		await fireEvent.click(getByRole('button', { name: 'Save Changes' }));

		await waitFor(() => expect(updateReceiptMock).toHaveBeenCalledTimes(1));
		expect(updateReceiptMock).toHaveBeenCalledWith('rcpt-edit-1', {
			merchant_name: 'Target',
			order_id: 'ORD-100',
			receipt_date: '2026-12-17',
			total_amount: '95.7',
			tax_amount: '7.5',
			shipping_amount: '5',
			discount_amount: '2.5',
			line_items: [
				{
					description: 'Coffee',
					amount: '15.25',
					quantity: 1,
					suggested_category_id: null
				}
			]
		});
	});
});
